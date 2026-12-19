package patcher

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// patchServer serves patch files from a directory and records which paths were requested.
type patchServer struct {
	*httptest.Server
	dir string

	mu        sync.Mutex
	requested []string
}

func newPatchServer(t *testing.T) *patchServer {
	s := &patchServer{dir: t.TempDir()}
	files := http.FileServer(http.Dir(s.dir))
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requested = append(s.requested, strings.TrimPrefix(r.URL.Path, "/"))
		s.mu.Unlock()
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *patchServer) add(t *testing.T, remotePath string, data []byte) {
	path := filepath.Join(s.dir, filepath.FromSlash(remotePath))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, data, 0644))
}

// takeRequested returns the sorted requested paths and resets the list.
func (s *patchServer) takeRequested() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.requested
	s.requested = nil
	sort.Strings(r)
	return r
}

func readTestdata(t *testing.T, name string) []byte {
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, data, 0644))
}

func runTestPatcher(t *testing.T, installDir string, baseUrl string, instructionsJson []byte, legacyXDelta string) error {
	instructions, err := DecodeInstructions(instructionsJson)
	require.NoError(t, err)
	u, err := url.Parse(baseUrl)
	require.NoError(t, err)
	return RunPatcher(context.Background(), instructions, PatcherConfig{
		BaseUrl:             u,
		InstallDir:          installDir,
		Product:             "test_product",
		VerifyWorkers:       2,
		DownloadWorkers:     2,
		ApplyWorkers:        2,
		LegacyXDeltaBinPath: legacyXDelta,
		DownloadConfig: DownloadConfig{
			MaxAttempts:              1,
			RetryBaseDelay:           10 * time.Millisecond,
			RetryWaitIncrementFactor: 1,
			DownloadSpeedWindow:      1,
			DownloadRequestTimeout:   10 * time.Second,
			DownloadStallTimeout:     10 * time.Second,
		},
		ProgressInterval: 10 * time.Millisecond,
		ProgressFunc:     func(Progress) {},
	})
}

// TestRunPatcherEndToEnd runs the whole verify, download and apply flow against a local HTTP server,
// using real xdelta3 patches (see xdelta_test.go for how the fixtures were made). It runs with the
// built-in decoder and, if xdelta3 is in PATH, with --legacy-xdelta.
func TestRunPatcherEndToEnd(t *testing.T) {
	t.Run("native", func(t *testing.T) { testRunPatcherEndToEnd(t, "") })
	t.Run("legacy", func(t *testing.T) {
		if _, err := exec.LookPath("xdelta3"); err != nil {
			t.Skip("xdelta3 not in PATH")
		}
		testRunPatcherEndToEnd(t, "xdelta3")
	})
}

func testRunPatcherEndToEnd(t *testing.T, legacyXDelta string) {
	oldData := readTestdata(t, "old.txt")
	newData := readTestdata(t, "new.txt")
	deltaPatch := readTestdata(t, "delta.xd3")
	fullPatch := readTestdata(t, "full.xd3")

	// Hashes in instructions.json are uppercase.
	upperHash := func(data []byte) string { return strings.ToUpper(HashBytes(data)) }
	oldHash, newHash := upperHash(oldData), upperHash(newData)
	deltaHash, fullHash := upperHash(deltaPatch), upperHash(fullPatch)

	server := newPatchServer(t)
	deltaRemotePath := "delta/" + newHash + "_from_" + oldHash
	fullRemotePath := "full/" + newHash
	server.add(t, deltaRemotePath, deltaPatch)
	server.add(t, fullRemotePath, fullPatch)

	type rawInstr struct {
		Path            string
		OldHash         string
		NewHash         *string
		CompressedHash  *string
		DeltaHash       *string
		HasDelta        bool
		FileSize        int64
		FullReplaceSize int64
		DeltaSize       int64
	}
	updated := func(path string) rawInstr {
		return rawInstr{
			Path:            path,
			OldHash:         oldHash,
			NewHash:         &newHash,
			CompressedHash:  &fullHash,
			DeltaHash:       &deltaHash,
			HasDelta:        true,
			FileSize:        int64(len(newData)),
			FullReplaceSize: int64(len(fullPatch)),
			DeltaSize:       int64(len(deltaPatch)),
		}
	}
	instructionsJson, err := json.Marshal([]rawInstr{
		// Has the old version: gets the delta patch.
		updated(`Game\delta.txt`),
		// Doesn't exist yet: gets the full patch.
		updated(`Game\Sub\new.txt`),
		// Already up to date: untouched.
		updated(`Game\current.txt`),
		// Modified locally so the delta doesn't apply: gets the full patch.
		updated(`Game\modified.txt`),
		// Removed in the new version: gets deleted.
		{Path: `Game\obsolete.txt`, OldHash: oldHash},
		// Executables get marked executable, whether newly installed or already up to date.
		updated(`Game\Binaries\Game.exe`),
		updated(`Game\Binaries\Current.exe`),
	})
	require.NoError(t, err)

	installDir := t.TempDir()
	game := filepath.Join(installDir, "Game")
	writeFile(t, filepath.Join(game, "delta.txt"), oldData)
	writeFile(t, filepath.Join(game, "current.txt"), newData)
	writeFile(t, filepath.Join(game, "modified.txt"), append([]byte("local edit\n"), oldData...))
	writeFile(t, filepath.Join(game, "obsolete.txt"), oldData)
	writeFile(t, filepath.Join(game, "Binaries", "Current.exe"), newData)

	require.NoError(t, runTestPatcher(t, installDir, server.URL+"/", instructionsJson, legacyXDelta))

	// The full patch is shared by both files that need it, so it's downloaded once.
	require.Equal(t, []string{deltaRemotePath, fullRemotePath}, server.takeRequested())
	for _, name := range []string{"delta.txt", filepath.Join("Sub", "new.txt"), "current.txt", "modified.txt"} {
		data, err := os.ReadFile(filepath.Join(game, name))
		require.NoError(t, err)
		require.Equal(t, newData, data, "content of %s", name)
	}
	require.NoFileExists(t, filepath.Join(game, "obsolete.txt"))
	require.NoDirExists(t, filepath.Join(installDir, "patch"))
	if runtime.GOOS != "windows" {
		for _, name := range []string{"Game.exe", "Current.exe"} {
			info, err := os.Stat(filepath.Join(game, "Binaries", name))
			require.NoError(t, err)
			require.NotZero(t, info.Mode().Perm()&0100, "%s should be executable", name)
		}
		info, err := os.Stat(filepath.Join(game, "current.txt"))
		require.NoError(t, err)
		require.Zero(t, info.Mode().Perm()&0111, "current.txt should not be executable")
	}

	manifest, err := ReadManifest(installDir, "test_product")
	require.NoError(t, err)
	for _, name := range []string{"delta.txt", filepath.Join("Sub", "new.txt"), "current.txt", "modified.txt", filepath.Join("Binaries", "Game.exe"), filepath.Join("Binaries", "Current.exe")} {
		path := filepath.Join("Game", name)
		info, err := os.Stat(filepath.Join(installDir, path))
		require.NoError(t, err)
		checksum, ok := manifest.Get(path, info.ModTime())
		require.True(t, ok, "manifest entry for %s", path)
		require.True(t, HashEqual(newHash, checksum), "manifest checksum for %s", path)
	}

	t.Run("second run does nothing", func(t *testing.T) {
		require.NoError(t, runTestPatcher(t, installDir, server.URL+"/", instructionsJson, legacyXDelta))
		require.Empty(t, server.takeRequested())
		data, err := os.ReadFile(filepath.Join(game, "delta.txt"))
		require.NoError(t, err)
		require.Equal(t, newData, data)
	})
}

// TestRunPatcherBadPatch checks that a patch which downloads fine (matching checksum) but produces the
// wrong output fails the run and leaves the original file alone.
func TestRunPatcherBadPatch(t *testing.T) {
	oldData := readTestdata(t, "old.txt")
	newData := readTestdata(t, "new.txt")
	deltaPatch := readTestdata(t, "delta.xd3")

	// Claim the patch produces something else than it does.
	upperHash := func(data []byte) string { return strings.ToUpper(HashBytes(data)) }
	oldHash, deltaHash := upperHash(oldData), upperHash(deltaPatch)
	wrongNewHash := upperHash(append([]byte("something else"), newData...))
	fullHash := upperHash([]byte("unused"))

	server := newPatchServer(t)
	server.add(t, "delta/"+wrongNewHash+"_from_"+oldHash, deltaPatch)

	instructionsJson, err := json.Marshal([]map[string]any{{
		"Path":            "file.txt",
		"OldHash":         oldHash,
		"NewHash":         wrongNewHash,
		"CompressedHash":  fullHash,
		"DeltaHash":       deltaHash,
		"HasDelta":        true,
		"FileSize":        len(newData),
		"FullReplaceSize": 1,
		"DeltaSize":       len(deltaPatch),
	}})
	require.NoError(t, err)

	installDir := t.TempDir()
	writeFile(t, filepath.Join(installDir, "file.txt"), oldData)

	err = runTestPatcher(t, installDir, server.URL+"/", instructionsJson, "")
	require.ErrorContains(t, err, "expected it to produce file with checksum")

	data, err := os.ReadFile(filepath.Join(installDir, "file.txt"))
	require.NoError(t, err)
	require.Equal(t, oldData, data)
}
