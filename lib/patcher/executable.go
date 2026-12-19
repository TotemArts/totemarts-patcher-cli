package patcher

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// executableExtensions are the (lowercase) extensions of files that should be marked executable.
var executableExtensions = map[string]struct{}{
	".exe": {},
	".sh":  {},
}

// IsExecutableName reports whether a file should be executable based on its name.
func IsExecutableName(path string) bool {
	_, found := executableExtensions[strings.ToLower(filepath.Ext(path))]
	return found
}

// EnsureExecutable adds execute permission to a file for everyone that can read it.
// It's a no-op on Windows, which has no execute bit, and if the permission is already there.
func EnsureExecutable(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to get basic metadata of '%s': %w", path, err)
	}
	mode := info.Mode().Perm()
	// Mirror the read bits onto the execute bits, so 0644 becomes 0755 and 0600 becomes 0700.
	wanted := mode | (mode&0444)>>2
	if wanted == mode {
		return nil
	}

	if err := os.Chmod(path, wanted); err != nil {
		return fmt.Errorf("failed to mark '%s' as executable: %w", path, err)
	}

	return nil
}
