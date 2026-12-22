package patcher

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsExecutableName(t *testing.T) {
	require.True(t, IsExecutableName(filepath.Join("Binaries", "Win64", "UDK.exe")))
	require.True(t, IsExecutableName("Launcher.EXE"))
	require.True(t, IsExecutableName("run.sh"))
	require.False(t, IsExecutableName(filepath.Join("Binaries", "Win64", "steam_api64.dll")))
	require.False(t, IsExecutableName("readme.txt"))
	require.False(t, IsExecutableName("exe"))
}

func TestEnsureExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no execute bit on Windows")
	}
	for _, tc := range []struct{ from, to os.FileMode }{
		{0644, 0755},
		{0600, 0700},
		{0755, 0755},
		{0640, 0750},
	} {
		path := filepath.Join(t.TempDir(), "game.exe")
		require.NoError(t, os.WriteFile(path, []byte("MZ"), 0600))
		require.NoError(t, os.Chmod(path, tc.from))
		require.NoError(t, EnsureExecutable(path))
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, tc.to, info.Mode().Perm(), "from %o", tc.from)
	}
}
