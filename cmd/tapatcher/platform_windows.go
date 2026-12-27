package main

import (
	"fmt"
	"os"

	"github.com/TotemArts/totemarts-patcher-cli/lib/folderaccess"
)

// PlatformCommands are the commands that only exist on this OS.
type PlatformCommands struct {
	GrantAccess struct {
		Folder string `arg:"" name:"folder" help:"Full path of the game folder, created if needed."`
	} `cmd:"" help:"Ask for administrator permission to give yourself write access to a game folder. Exits with 1223 if declined."`
	// Used by grant-access itself, once it runs as administrator.
	GrantAccessElevated struct {
		Folder  string `arg:"" name:"folder"`
		UserSid string `arg:"" name:"user-sid"`
	} `cmd:"" hidden:""`
}

// runPlatformCommand returns false if there is no such command.
func runPlatformCommand(command string) bool {
	var err error
	switch command {
	case "grant-access <folder>":
		err = folderaccess.Request(CLI.GrantAccess.Folder, func(dir, userSid string) []string {
			return []string{"grant-access-elevated", dir, userSid}
		})
	case "grant-access-elevated <folder> <user-sid>":
		err = folderaccess.Grant(CLI.GrantAccessElevated.Folder, CLI.GrantAccessElevated.UserSid)
	default:
		return false
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(folderaccess.ExitCode(err))
	}
	return true
}
