package patcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/TotemArts/totemarts-patcher-cli/lib/vcdiff"
	"golang.org/x/exp/mmap"
)

// A PatchApplier applies xdelta3 patches.
type PatchApplier interface {
	// ApplyPatch applies a patch, writing the result to newPath and validating its checksum at the
	// same time. If oldPath is not nil it's a delta patch, otherwise it's a full patch.
	ApplyPatch(
		ctx context.Context,
		oldPath *string,
		patchPath string,
		newPath string,
		expectedChecksum string,
		expectedSize int64,
	) error
}

// NativeXDelta applies patches with the built-in decoder (lib/vcdiff).
type NativeXDelta struct{}

func (NativeXDelta) ApplyPatch(
	ctx context.Context,
	oldPath *string,
	patchPath string,
	newPath string,
	expectedChecksum string,
	expectedSize int64,
) error {
	what := describePatch(oldPath, patchPath, newPath)

	patch, patchSize, err := openWithSize(patchPath)
	if err != nil {
		return fmt.Errorf("%s failed (open patch): %w", what, err)
	}
	defer patch.Close()

	var source io.ReaderAt
	var sourceSize int64
	if oldPath != nil {
		oldFile, size, err := openWithSize(*oldPath)
		if err != nil {
			return fmt.Errorf("%s failed (open old file): %w", what, err)
		}
		defer oldFile.Close()
		source, sourceSize = oldFile, size

		// Delta patches often have many small copies from all over the old file. Reading those
		// through a memory mapping avoids a syscall per copy, which is about twice as fast.
		if size > 0 {
			if mapped, err := mmap.Open(*oldPath); err == nil {
				defer mapped.Close()
				source, sourceSize = mapped, int64(mapped.Len())
			} else {
				LogVerbose(ctx, "Memory mapping '%s' failed, using regular reads: %s", *oldPath, err)
			}
		}
	}

	return writeVerified(what, newPath, expectedChecksum, expectedSize, func(out io.Writer) error {
		return vcdiff.Decode(ctx, source, sourceSize, patch, patchSize, out)
	})
}

// ExternalXDelta applies patches by running an xdelta3 binary. This was the only method before the
// built-in decoder existed and is kept as a fallback.
type ExternalXDelta struct {
	// Path to the binary.
	binPath string
}

// NewExternalXDelta creates an ExternalXDelta instance.
//
// If the binPath is just a basename without directory it will be looked up in PATH.
// To use binary in the current directory use something like './xdelta3'.
func NewExternalXDelta(binPath string) (*ExternalXDelta, error) {
	if dir, _ := filepath.Split(binPath); dir == "" {
		realPath, err := exec.LookPath(binPath)
		if err != nil {
			return nil, fmt.Errorf("failed to find '%s' in PATH: %w", binPath, err)
		}
		return &ExternalXDelta{binPath: realPath}, nil
	}
	if _, err := os.Stat(binPath); err != nil {
		return nil, fmt.Errorf("failed to find '%s': %w", binPath, err)
	}
	return &ExternalXDelta{binPath: binPath}, nil
}

func (x ExternalXDelta) ApplyPatch(
	ctx context.Context,
	oldPath *string,
	patchPath string,
	newPath string,
	expectedChecksum string,
	expectedSize int64,
) error {
	what := describePatch(oldPath, patchPath, newPath)

	// Check the inputs exist up front, for the same errors as the native implementation.
	if _, err := os.Stat(patchPath); err != nil {
		return fmt.Errorf("%s failed (open patch): %w", what, err)
	}
	// Decompress, source window <num>, force overwrite, write to stdout.
	// Source window number is copied from Vue/Electron launcher.
	args := []string{"-d", "-B", "536870912", "-f", "-c"}
	if oldPath != nil {
		if _, err := os.Stat(*oldPath); err != nil {
			return fmt.Errorf("%s failed (open old file): %w", what, err)
		}
		// Source file to copy from.
		args = append(args, "-s", *oldPath)
	}
	args = append(args, patchPath)

	return writeVerified(what, newPath, expectedChecksum, expectedSize, func(out io.Writer) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		cmd := exec.CommandContext(ctx, x.binPath, args...)
		// If writing fails (e.g. output larger than expected) there's no point letting xdelta
		// continue, so kill it.
		stdout := &cancelOnErrorWriter{w: out, cancel: cancel}
		var stderr bytes.Buffer
		cmd.Stdout = stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if stdout.err != nil {
			return stdout.err
		}
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return fmt.Errorf("%w; xdelta said: %s", err, msg)
			}
			return err
		}
		return nil
	})
}

func describePatch(oldPath *string, patchPath string, newPath string) string {
	if oldPath == nil {
		return fmt.Sprintf("applying full patch '%s' to get '%s'", patchPath, newPath)
	}
	return fmt.Sprintf("applying delta patch '%s' to '%s' to get '%s'", patchPath, *oldPath, newPath)
}

// writeVerified creates newPath and fills it with what produce writes, checking the size and
// checksum of the output along the way.
func writeVerified(
	what string,
	newPath string,
	expectedChecksum string,
	expectedSize int64,
	produce func(out io.Writer) error,
) error {
	var file *os.File
	var err error
	if expectedSize > 0 {
		file, err = CreateWithSizeHint(newPath, expectedSize)
		if err != nil {
			log.Printf(
				"Creating '%s' for writing with preallocation for size %d failed, falling back to plain open: %s",
				newPath, expectedSize, err)
			// There's one weird edge case here, if the fallback implementation (OS is not Windows and not Linux)
			// is used os.Create is already the entire fallback so it boils down to os.Create then try os.Create.
			// Because both the Windows and Linux preallocation implementation open a file for writing it's possible
			// for those that there are two errors from os.Create (or windows.CreateFile) as well.
			file, err = os.Create(newPath)
		}
	} else {
		file, err = os.Create(newPath)
	}
	if err != nil {
		return fmt.Errorf("%s failed (create file): %w", what, err)
	}
	defer file.Close()

	// Validating the checksum while writing saves a lot of time because we don't have to read the
	// file again later.
	hash := sha256.New()
	var out io.Writer = io.MultiWriter(file, hash)
	if expectedSize > 0 {
		// A bad patch can describe a lot of output in a few bytes, don't fill the disk before the
		// checksum check gets a chance to reject it.
		out = &sizeLimitWriter{w: out, remaining: expectedSize}
	}
	if err := produce(out); err != nil {
		return fmt.Errorf("%s failed: %w", what, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("%s failed (close file): %w", what, err)
	}

	checksum := hex.EncodeToString(hash.Sum(nil))
	if !HashEqual(checksum, expectedChecksum) {
		return fmt.Errorf("%s failed: expected it to produce file with checksum %s but got %s",
			what, strings.ToUpper(expectedChecksum), strings.ToUpper(checksum))
	}

	return nil
}

func openWithSize(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// sizeLimitWriter fails writes that would exceed a size limit.
type sizeLimitWriter struct {
	w         io.Writer
	remaining int64
}

func (s *sizeLimitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > s.remaining {
		return 0, fmt.Errorf("output is larger than the expected size")
	}
	n, err := s.w.Write(p)
	s.remaining -= int64(n)
	return n, err
}

// cancelOnErrorWriter calls cancel and remembers the error when a write fails.
type cancelOnErrorWriter struct {
	w      io.Writer
	cancel func()
	err    error
}

func (c *cancelOnErrorWriter) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n, err := c.w.Write(p)
	if err != nil {
		c.err = err
		c.cancel()
	}
	return n, err
}
