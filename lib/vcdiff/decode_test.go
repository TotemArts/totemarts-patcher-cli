package vcdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// prng is a tiny xorshift generator. It's used instead of math/rand so the generated test files
// (which the committed fixtures were made from) can never change between Go versions.
type prng uint64

func (p *prng) next() uint64 {
	x := uint64(*p)
	x ^= x << 13
	x ^= x >> 7
	x ^= x << 17
	*p = prng(x)
	return x
}

func (p *prng) intn(n int) int {
	return int(p.next() % uint64(n))
}

// genPair generates an "old" file and a "new" file that is an edited version of it. The content is
// word salad so LZMA has something to compress, and the edits produce all instruction types:
// copies from the source (in and out of order), adds, runs and copies within the target.
func genPair(seed uint64, size int) (oldData, newData []byte) {
	r := prng(seed*0x9E3779B97F4A7C15 + 1)
	words := make([][]byte, 500)
	for i := range words {
		w := make([]byte, 2+r.intn(9))
		for j := range w {
			w[j] = byte('a' + r.intn(26))
		}
		words[i] = w
	}
	text := func(n int) []byte {
		var b []byte
		for len(b) < n {
			b = append(b, words[r.intn(len(words))]...)
			b = append(b, ' ')
		}
		return b[:n]
	}

	oldData = text(size)
	newData = make([]byte, 0, size+size/4)
	for pos := 0; pos < len(oldData); {
		chunk := 1000 + r.intn(20000)
		if pos+chunk > len(oldData) {
			chunk = len(oldData) - pos
		}
		switch op := r.intn(100); {
		case op < 60: // Keep.
			newData = append(newData, oldData[pos:pos+chunk]...)
		case op < 75: // Replace.
			newData = append(newData, text(chunk)...)
		case op < 85: // Delete.
		case op < 92: // Run of one byte, then keep.
			newData = append(newData, bytes.Repeat([]byte{byte(r.intn(256))}, 100+r.intn(5000))...)
			newData = append(newData, oldData[pos:pos+chunk]...)
		default: // Moved block from elsewhere in the old file, then keep.
			from := r.intn(len(oldData) - chunk + 1)
			newData = append(newData, oldData[from:from+chunk]...)
			newData = append(newData, oldData[pos:pos+chunk]...)
		}
		pos += chunk
	}
	return oldData, newData
}

func decodeBytes(source, patch []byte) ([]byte, error) {
	var out bytes.Buffer
	var err error
	if source == nil {
		err = Decode(context.Background(), nil, 0, bytes.NewReader(patch), int64(len(patch)), &out)
	} else {
		err = Decode(context.Background(), bytes.NewReader(source), int64(len(source)),
			bytes.NewReader(patch), int64(len(patch)), &out)
	}
	return out.Bytes(), err
}

// Committed fixtures, made with xdelta3 3.2.2 from genPair(fixtureSeed, fixtureSize).
// Regenerate with: VCDIFF_REGEN_FIXTURES=1 go test ./lib/vcdiff -run TestRegenerateFixtures
const (
	fixtureSeed = 1
	fixtureSize = 128 << 10
)

type fixture struct {
	name  string
	delta bool
	args  []string
	// If set, decoding is expected to fail with this error.
	wantErr error
}

var fixtures = []fixture{
	{name: "delta_lzma", delta: true, args: []string{"-S", "lzma", "-W", "32768"}},
	{name: "full_lzma", args: []string{"-S", "lzma", "-W", "32768"}},
	{name: "delta_nocomp", delta: true, args: []string{"-S", "none", "-W", "16384"}},
	{name: "full_nocomp", args: []string{"-S", "none", "-W", "16384"}},
	{name: "delta_noadler", delta: true, args: []string{"-n", "-S", "lzma", "-W", "32768"}},
	{name: "delta_small_srcwin", delta: true, args: []string{"-S", "lzma", "-B", "16384", "-W", "16384"}},
	{name: "delta_djw", delta: true, args: []string{"-S", "djw", "-W", "32768"}, wantErr: ErrUnsupported},
}

func fixturePath(name string) string {
	return filepath.Join("testdata", name+".xd3")
}

func TestRegenerateFixtures(t *testing.T) {
	if os.Getenv("VCDIFF_REGEN_FIXTURES") == "" {
		t.Skip("set VCDIFF_REGEN_FIXTURES=1 to regenerate fixtures")
	}
	bin, err := exec.LookPath("xdelta3")
	require.NoError(t, err)
	oldData, newData := genPair(fixtureSeed, fixtureSize)
	for _, f := range fixtures {
		patch := runXdelta3(t, bin, f.args, oldData, newData, f.delta)
		require.NoError(t, os.WriteFile(fixturePath(f.name), patch, 0644))
	}
}

func TestFixtures(t *testing.T) {
	oldData, newData := genPair(fixtureSeed, fixtureSize)
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			patch, err := os.ReadFile(fixturePath(f.name))
			require.NoError(t, err)
			var source []byte
			if f.delta {
				source = oldData
			}
			got, err := decodeBytes(source, patch)
			if f.wantErr != nil {
				require.ErrorIs(t, err, f.wantErr)
				return
			}
			require.NoError(t, err)
			require.True(t, bytes.Equal(newData, got), "decoded output differs from expected")
		})
	}
}

// runXdelta3 encodes a patch with the xdelta3 binary.
func runXdelta3(t testing.TB, bin string, args []string, oldData, newData []byte, delta bool) []byte {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old")
	newPath := filepath.Join(dir, "new")
	patchPath := filepath.Join(dir, "patch")
	require.NoError(t, os.WriteFile(oldPath, oldData, 0644))
	require.NoError(t, os.WriteFile(newPath, newData, 0644))
	fullArgs := append([]string{"-e", "-f"}, args...)
	if delta {
		fullArgs = append(fullArgs, "-s", oldPath)
	}
	fullArgs = append(fullArgs, newPath, patchPath)
	out, err := exec.Command(bin, fullArgs...).CombinedOutput()
	require.NoError(t, err, "xdelta3 %v: %s", fullArgs, out)
	patch, err := os.ReadFile(patchPath)
	require.NoError(t, err)
	return patch
}

// TestAgainstXdelta3 compares against patches freshly made by the xdelta3 binary, if available.
// This covers larger files and xdelta3's default window size, which would make for big fixtures.
func TestAgainstXdelta3(t *testing.T) {
	bin, err := exec.LookPath("xdelta3")
	if err != nil {
		t.Skip("xdelta3 not in PATH")
	}
	if testing.Short() {
		t.Skip("skipping in short mode")
	}

	type pair struct {
		name             string
		oldData, newData []byte
	}
	var pairs []pair
	for seed, size := range map[uint64]int{2: 1 << 20, 3: 9 << 20} {
		o, n := genPair(seed, size)
		pairs = append(pairs, pair{fmt.Sprintf("seed%d_%dk", seed, size>>10), o, n})
	}
	o, _ := genPair(4, 1<<20)
	pairs = append(pairs,
		pair{"identical", o, o},
		pair{"empty_new", o, nil},
		pair{"empty_old", nil, o},
		pair{"both_empty", nil, nil},
	)

	argSets := map[string][]string{
		"lzma":        {"-S", "lzma"},
		"none":        {"-S", "none"},
		"lzma_level9": {"-S", "lzma", "-9"},
	}
	for _, p := range pairs {
		for argName, args := range argSets {
			for _, delta := range []bool{true, false} {
				name := fmt.Sprintf("%s/%s/delta=%v", p.name, argName, delta)
				t.Run(name, func(t *testing.T) {
					patch := runXdelta3(t, bin, args, p.oldData, p.newData, delta)
					var source []byte
					if delta {
						source = p.oldData
						if source == nil {
							source = []byte{}
						}
					}
					got, err := decodeBytes(source, patch)
					require.NoError(t, err)
					require.True(t, bytes.Equal(p.newData, got), "decoded output differs from expected")
				})
			}
		}
	}
}

func TestErrors(t *testing.T) {
	oldData, _ := genPair(fixtureSeed, fixtureSize)
	patch, err := os.ReadFile(fixturePath("delta_lzma"))
	require.NoError(t, err)

	t.Run("not vcdiff", func(t *testing.T) {
		_, err := decodeBytes(nil, []byte("hello world"))
		require.ErrorIs(t, err, ErrCorrupt)
	})
	t.Run("empty patch", func(t *testing.T) {
		_, err := decodeBytes(nil, nil)
		require.ErrorIs(t, err, ErrCorrupt)
	})
	t.Run("missing source", func(t *testing.T) {
		_, err := decodeBytes(nil, patch)
		require.ErrorIs(t, err, ErrCorrupt)
	})
	t.Run("wrong source", func(t *testing.T) {
		otherOld, _ := genPair(fixtureSeed+100, fixtureSize)
		_, err := decodeBytes(otherOld, patch)
		require.ErrorIs(t, err, ErrCorrupt)
	})
	t.Run("short source", func(t *testing.T) {
		_, err := decodeBytes(oldData[:len(oldData)/2], patch)
		require.ErrorIs(t, err, ErrCorrupt)
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := Decode(ctx, bytes.NewReader(oldData), int64(len(oldData)),
			bytes.NewReader(patch), int64(len(patch)), &bytes.Buffer{})
		require.ErrorIs(t, err, context.Canceled)
	})
}

// TestDamagedPatches truncates and bit flips patches to check bad input produces errors rather than
// panics. A patch truncated exactly at a window boundary is still a valid patch, and some bytes
// (like the application header) don't affect the output, so success is allowed as long as the
// output is correct up to that point.
func TestDamagedPatches(t *testing.T) {
	oldData, newData := genPair(fixtureSeed, fixtureSize)
	for _, name := range []string{"delta_lzma", "full_nocomp"} {
		t.Run(name, func(t *testing.T) {
			patch, err := os.ReadFile(fixturePath(name))
			require.NoError(t, err)
			source := oldData
			if name == "full_nocomp" {
				source = nil
			}
			step := 1
			if len(patch) > 4000 {
				step = len(patch) / 4000
			}
			for n := 0; n < len(patch); n += step {
				got, err := decodeBytes(source, patch[:n])
				if err == nil {
					require.True(t, bytes.HasPrefix(newData, got), "truncated at %d", n)
				}
			}
			damaged := make([]byte, len(patch))
			for i := 0; i < len(patch); i += step {
				copy(damaged, patch)
				damaged[i] ^= 1 << (i % 8)
				_, _ = decodeBytes(source, damaged)
			}
		})
	}
}

func FuzzDecode(f *testing.F) {
	oldData, _ := genPair(fixtureSeed, 4096)
	for _, fx := range fixtures {
		if patch, err := os.ReadFile(fixturePath(fx.name)); err == nil && len(patch) < 64<<10 {
			f.Add(patch)
		}
	}
	f.Fuzz(func(t *testing.T, patch []byte) {
		// A few bytes per window can describe 64 MiB of output, cap it to keep the fuzzer fast.
		for _, source := range [][]byte{oldData, nil} {
			var srcReader io.ReaderAt
			if source != nil {
				srcReader = bytes.NewReader(source)
			}
			_ = Decode(context.Background(), srcReader, int64(len(source)),
				bytes.NewReader(patch), int64(len(patch)), &limitedWriter{remaining: 1 << 20})
		}
	})
}

type limitedWriter struct {
	remaining int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		return 0, errors.New("output limit reached")
	}
	w.remaining -= len(p)
	return len(p), nil
}

func TestDefaultCodeTable(t *testing.T) {
	// Spot checks against RFC 3284 section 5.6.
	require.Equal(t, codeEntry{{typ: instRun}}, defaultCodeTable[0])
	require.Equal(t, codeEntry{{typ: instAdd, size: 17}}, defaultCodeTable[18])
	require.Equal(t, codeEntry{{typ: instCopy, size: 0, mode: 0}}, defaultCodeTable[19])
	require.Equal(t, codeEntry{{typ: instCopy, size: 18, mode: 8}}, defaultCodeTable[162])
	require.Equal(t, codeEntry{{typ: instAdd, size: 1}, {typ: instCopy, size: 4, mode: 0}}, defaultCodeTable[163])
	require.Equal(t, codeEntry{{typ: instAdd, size: 4}, {typ: instCopy, size: 6, mode: 5}}, defaultCodeTable[234])
	require.Equal(t, codeEntry{{typ: instAdd, size: 1}, {typ: instCopy, size: 4, mode: 6}}, defaultCodeTable[235])
	require.Equal(t, codeEntry{{typ: instCopy, size: 4, mode: 8}, {typ: instAdd, size: 1}}, defaultCodeTable[255])
}

func BenchmarkDecodeFull(b *testing.B) {
	benchmarkDecode(b, false)
}

func BenchmarkDecodeDelta(b *testing.B) {
	benchmarkDecode(b, true)
}

func benchmarkDecode(b *testing.B, delta bool) {
	bin, err := exec.LookPath("xdelta3")
	if err != nil {
		b.Skip("xdelta3 not in PATH")
	}
	oldData, newData := genPair(5, 32<<20)
	patch := runXdelta3(b, bin, []string{"-S", "lzma"}, oldData, newData, delta)

	// Use real files, as the patcher does.
	dir := b.TempDir()
	oldPath, patchPath := filepath.Join(dir, "old"), filepath.Join(dir, "patch")
	require.NoError(b, os.WriteFile(oldPath, oldData, 0644))
	require.NoError(b, os.WriteFile(patchPath, patch, 0644))
	oldFile, err := os.Open(oldPath)
	require.NoError(b, err)
	defer oldFile.Close()
	patchFile, err := os.Open(patchPath)
	require.NoError(b, err)
	defer patchFile.Close()

	b.SetBytes(int64(len(newData)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var err error
		if delta {
			err = Decode(context.Background(), oldFile, int64(len(oldData)), patchFile, int64(len(patch)), io.Discard)
		} else {
			err = Decode(context.Background(), nil, 0, patchFile, int64(len(patch)), io.Discard)
		}
		if err != nil {
			b.Fatal(err)
		}
	}
}
