package patcher

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// testAppliers returns the patch appliers to test, by name. The external one is only included if
// xdelta3 is in PATH.
func testAppliers(t *testing.T) map[string]PatchApplier {
	appliers := map[string]PatchApplier{"native": NativeXDelta{}}
	if _, err := exec.LookPath("xdelta3"); err == nil {
		external, err := NewExternalXDelta("xdelta3")
		require.NoError(t, err)
		appliers["external"] = external
	} else {
		t.Log("xdelta3 not in PATH, not testing ExternalXDelta")
	}
	return appliers
}

// Fixtures in testdata were made with: xdelta3 -e -S lzma [-s old.txt] new.txt <patch>
func TestApplyPatch(t *testing.T) {
	ctx := context.Background()
	oldPath := filepath.Join("testdata", "old.txt")
	expected, err := os.ReadFile(filepath.Join("testdata", "new.txt"))
	require.NoError(t, err)
	checksum := HashBytes(expected)

	for name, applier := range testAppliers(t) {
		t.Run(name, func(t *testing.T) {
			t.Run("delta", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				err := applier.ApplyPatch(ctx, &oldPath, filepath.Join("testdata", "delta.xd3"), newPath, checksum, int64(len(expected)))
				require.NoError(t, err)
				actual, err := os.ReadFile(newPath)
				require.NoError(t, err)
				require.Equal(t, expected, actual)
			})

			t.Run("full", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				err := applier.ApplyPatch(ctx, nil, filepath.Join("testdata", "full.xd3"), newPath, checksum, 0)
				require.NoError(t, err)
				actual, err := os.ReadFile(newPath)
				require.NoError(t, err)
				require.Equal(t, expected, actual)
			})

			t.Run("checksum mismatch", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				err := applier.ApplyPatch(ctx, nil, filepath.Join("testdata", "full.xd3"), newPath, HashBytes([]byte("nope")), 0)
				require.ErrorContains(t, err, "expected it to produce file with checksum")
			})

			t.Run("larger than expected", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				err := applier.ApplyPatch(ctx, nil, filepath.Join("testdata", "full.xd3"), newPath, checksum, int64(len(expected)-1))
				require.ErrorContains(t, err, "larger than the expected size")
			})

			t.Run("wrong old file", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				wrongOld := filepath.Join("testdata", "new.txt")
				err := applier.ApplyPatch(ctx, &wrongOld, filepath.Join("testdata", "delta.xd3"), newPath, checksum, 0)
				require.Error(t, err)
			})

			t.Run("missing old file", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				missing := filepath.Join(t.TempDir(), "missing")
				err := applier.ApplyPatch(ctx, &missing, filepath.Join("testdata", "delta.xd3"), newPath, checksum, 0)
				require.ErrorIs(t, err, os.ErrNotExist)
			})

			t.Run("missing patch", func(t *testing.T) {
				newPath := filepath.Join(t.TempDir(), "new")
				missing := filepath.Join(t.TempDir(), "missing")
				err := applier.ApplyPatch(ctx, nil, missing, newPath, checksum, 0)
				require.ErrorIs(t, err, os.ErrNotExist)
			})
		})
	}
}

func TestNewExternalXDeltaMissingBinary(t *testing.T) {
	_, err := NewExternalXDelta("definitely-not-an-xdelta-binary")
	require.Error(t, err)
	_, err = NewExternalXDelta(filepath.Join(t.TempDir(), "xdelta3"))
	require.ErrorIs(t, err, os.ErrNotExist)
}
