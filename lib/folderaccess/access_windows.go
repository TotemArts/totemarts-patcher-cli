// Package folderaccess gives the user write access to a game folder in a protected
// place such as Program Files. Afterwards the launcher, patcher and game can use the
// folder without administrator rights.
package folderaccess

import (
	"errors"
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

// Request asks for administrator permission to give the current user access to a
// folder. It runs this program again as administrator, which shows the Windows
// permission prompt, and waits for it. elevatedArgs returns the arguments for that
// run, which has to call Grant.
func Request(dir string, elevatedArgs func(dir, userSid string) []string) error {
	// Don't show a prompt for something that will be refused.
	if err := checkFolder(dir); err != nil {
		return err
	}

	// Looked up here because the elevated run can be as another user, if an
	// administrator had to enter their password.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("find current user: %w", err)
	}

	return runElevated(elevatedArgs(dir, user.User.Sid.String())...)
}

// ExitCode returns the Windows error code for an error: 1223 if the user declined.
// The elevated run has no other way to tell what went wrong.
func ExitCode(err error) int {
	var errno syscall.Errno
	if errors.As(err, &errno) && errno != 0 {
		return int(errno)
	}
	return 1
}
