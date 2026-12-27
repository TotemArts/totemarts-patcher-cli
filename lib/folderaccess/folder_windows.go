package folderaccess

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Files that show a folder holds one of our games, or part of one. Matches
// isGameDir in the launcher.
var gameSigns = []string{
	"ta-manifest.json",
	`UDKGame\Config\DefaultRenegadeX.ini`,
	`patch\apply`,
}

// The "Modify" permission: everything except changing permissions or the owner.
const modifyAccess = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE |
	windows.FILE_GENERIC_EXECUTE | windows.DELETE

func refuse(dir, reason string) error {
	return fmt.Errorf("refusing %s: %s: %w", dir, reason, windows.ERROR_ACCESS_DENIED)
}

// isInside reports whether dir is parent or a folder in it.
func isInside(dir, parent string) bool {
	dir = strings.ToLower(filepath.Clean(dir))
	parent = strings.ToLower(filepath.Clean(parent))
	return dir == parent || strings.HasPrefix(dir, strings.TrimSuffix(parent, `\`)+`\`)
}

// checkFolder makes sure that giving a user access to a folder, which doesn't
// have to exist yet, affects nothing but a game. The launcher checks this too, but
// this program can't rely on being started by the launcher.
func checkFolder(dir string) error {
	if len(dir) < 4 || dir[1:3] != `:\` || filepath.Clean(dir) != dir || strings.Contains(dir[2:], ":") {
		return refuse(dir, "not a full path to a local folder")
	}

	windowsDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return fmt.Errorf("find Windows folder: %w", err)
	}
	if isInside(dir, windowsDir) {
		return refuse(dir, "part of Windows")
	}
	// Games can go inside these, but can't be given all of them.
	for _, id := range []*windows.KNOWNFOLDERID{
		windows.FOLDERID_ProgramFiles,
		windows.FOLDERID_ProgramFilesX86,
		windows.FOLDERID_ProgramData,
		windows.FOLDERID_UserProfiles,
	} {
		shared, err := windows.KnownFolderPath(id, windows.KF_FLAG_DONT_VERIFY)
		if err != nil {
			return fmt.Errorf("find shared folders: %w", err)
		}
		if isInside(shared, dir) {
			return refuse(dir, "shared by other programs")
		}
	}

	// A link could lead to a folder that isn't allowed.
	existing := dir
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if !errors.Is(err, fs.ErrNotExist) || parent == existing {
			return err
		}
		existing = parent
	}
	handle, err := openFolder(existing)
	if err != nil {
		return err
	}
	windows.CloseHandle(handle)
	if existing != dir {
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	for _, sign := range gameSigns {
		if _, err := os.Stat(filepath.Join(dir, sign)); err == nil {
			return nil
		}
	}
	return refuse(dir, "contains something other than a game")
}

// openFolder opens a folder, failing if any part of its path is a link. The folder
// can't be moved or replaced until the handle is closed.
func openFolder(dir string) (windows.Handle, error) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	handle, err := windows.CreateFile(path, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", dir, err)
	}

	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		windows.CloseHandle(handle)
		return 0, fmt.Errorf("resolve %s: %w", dir, err)
	}
	if n >= uint32(len(buf)) {
		windows.CloseHandle(handle)
		return 0, refuse(dir, "path is too long")
	}
	real := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`)
	if !strings.EqualFold(real, dir) {
		windows.CloseHandle(handle)
		return 0, refuse(dir, "leads to "+real)
	}
	return handle, nil
}

// Grant needs administrator rights for protected folders. It creates the folder if needed and lets the user change everything in
// it, now and in the future.
func Grant(dir, userSid string) error {
	if err := checkFolder(dir); err != nil {
		return err
	}
	// Only accounts of people. Groups such as Everyone have other prefixes.
	if !strings.HasPrefix(userSid, "S-1-5-21-") && !strings.HasPrefix(userSid, "S-1-12-1-") {
		return fmt.Errorf("%s is not a user: %w", userSid, windows.ERROR_INVALID_SID)
	}
	sid, err := windows.StringToSid(userSid)
	if err != nil {
		return fmt.Errorf("parse user %s: %w", userSid, err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Check again now that it exists, and keep it in place while changing it.
	handle, err := openFolder(dir)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)

	current, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read permissions of %s: %w", dir, err)
	}
	dacl, _, err := current.DACL()
	if err != nil {
		return fmt.Errorf("read permissions of %s: %w", dir, err)
	}
	updated, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: modifyAccess,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, dacl)
	if err != nil {
		return fmt.Errorf("build permissions: %w", err)
	}
	// Also updates the files already in the folder.
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION, nil, nil, updated, nil); err != nil {
		return fmt.Errorf("set permissions of %s: %w", dir, err)
	}
	return nil
}
