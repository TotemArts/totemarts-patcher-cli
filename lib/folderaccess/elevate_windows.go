//go:generate go run golang.org/x/sys/windows/mkwinsyscall -output zsyscall_windows.go elevate_windows.go

package folderaccess

//sys	shellExecuteEx(info *shellExecuteInfo) (err error) = shell32.ShellExecuteExW

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
)

// shellExecuteInfo is SHELLEXECUTEINFOW. The generator only does functions.
type shellExecuteInfo struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.HWND
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

// runElevated runs this program as administrator and waits for it to finish.
func runElevated(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}

	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}

	params, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return err
	}

	// ShellExecuteEx can use COM, which is set up per thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}

	info := shellExecuteInfo{
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync,
		lpVerb:       verb,
		lpFile:       file,
		lpParameters: params,
		// Hides the console window, not the permission prompt.
		nShow: windows.SW_HIDE,
	}

	info.cbSize = uint32(unsafe.Sizeof(info))
	if err := shellExecuteEx(&info); err != nil {
		return fmt.Errorf("start as administrator: %w", err)
	}
	defer windows.CloseHandle(info.hProcess)

	if _, err := windows.WaitForSingleObject(info.hProcess, windows.INFINITE); err != nil {
		return fmt.Errorf("wait for elevated run: %w", err)
	}

	var code uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &code); err != nil {
		return fmt.Errorf("get result of elevated run: %w", err)
	}

	if code != 0 {
		return fmt.Errorf("elevated run failed: %w", syscall.Errno(code))
	}

	return nil
}
