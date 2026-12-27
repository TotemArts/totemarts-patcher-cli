//go:build !windows

package main

// PlatformCommands are the commands that only exist on this OS.
type PlatformCommands struct{}

func runPlatformCommand(string) bool { return false }
