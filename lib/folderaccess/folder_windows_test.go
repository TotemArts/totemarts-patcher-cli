package folderaccess

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// tempDir is t.TempDir without links or short names such as RUNNER~1.
func tempDir(t *testing.T) string {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

func writeFile(t *testing.T, path string) {
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
}

func currentUser(t *testing.T) string {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	return user.User.Sid.String()
}

func TestCheckFolderRefusesSharedAndInvalidFolders(t *testing.T) {
	windowsDir, err := windows.GetSystemWindowsDirectory()
	require.NoError(t, err)
	for _, dir := range []string{
		"", "game", `\game`, `C:game`, `C:\`, `C:/game`, `C:\a\..\b`, `C:\game\`,
		`C:\game:stream`, `\\server\share\game`, `\\?\C:\game`,
		windowsDir, windowsDir + `\game`,
		os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"),
		os.Getenv("ProgramData"), filepath.Dir(os.Getenv("USERPROFILE")),
	} {
		require.ErrorIs(t, checkFolder(dir), windows.ERROR_ACCESS_DENIED, dir)
	}
}

func TestCheckFolderAllowsGameFolders(t *testing.T) {
	require.NoError(t, checkFolder(filepath.Join(os.Getenv("ProgramFiles"), "ta-test-game", "sub")))
	dir := tempDir(t)
	require.NoError(t, checkFolder(dir))
	writeFile(t, filepath.Join(dir, "other.txt"))
	require.ErrorIs(t, checkFolder(dir), windows.ERROR_ACCESS_DENIED)
	writeFile(t, filepath.Join(dir, "ta-manifest.json"))
	require.NoError(t, checkFolder(dir))
}

func TestCheckFolderRefusesLinks(t *testing.T) {
	root := tempDir(t)
	target := filepath.Join(root, "target")
	link := filepath.Join(root, "link")
	require.NoError(t, os.Mkdir(target, 0o755))
	require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", link, target).Run())
	require.ErrorIs(t, checkFolder(link), windows.ERROR_ACCESS_DENIED)
	require.ErrorIs(t, checkFolder(filepath.Join(link, "new")), windows.ERROR_ACCESS_DENIED)
	require.ErrorIs(t, Grant(filepath.Join(link, "new"), currentUser(t)), windows.ERROR_ACCESS_DENIED)
	require.NoDirExists(t, filepath.Join(target, "new"))
}

func TestGrantRefusesGroups(t *testing.T) {
	dir := filepath.Join(tempDir(t), "game")
	for _, sid := range []string{"S-1-1-0", "S-1-5-32-545", "S-1-5-11", "nonsense", ""} {
		require.Error(t, Grant(dir, sid), sid)
	}
	require.NoDirExists(t, dir)
}

func TestGrant(t *testing.T) {
	// Doesn't need administrator rights here, as the user owns the folder.
	dir := filepath.Join(tempDir(t), "It's $(a) & 100% é", "game")
	existing := filepath.Join(dir, "UDKGame", "file.txt")
	writeFile(t, existing)
	writeFile(t, filepath.Join(dir, "ta-manifest.json"))
	require.NoError(t, Grant(dir, currentUser(t)))

	acl, err := exec.Command("icacls", dir).CombinedOutput()
	require.NoError(t, err)
	// Inherited permissions have an extra (I).
	require.Contains(t, string(acl), ":(OI)(CI)(M)")
	acl, err = exec.Command("icacls", existing).CombinedOutput()
	require.NoError(t, err)
	require.Contains(t, string(acl), ":(I)(M)")
}

func TestExitCode(t *testing.T) {
	require.Equal(t, 1223, ExitCode(windows.ERROR_CANCELLED))
	require.Equal(t, 5, ExitCode(refuse("x", "y")))
	require.Equal(t, 1, ExitCode(os.ErrInvalid))
}
