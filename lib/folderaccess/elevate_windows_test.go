package folderaccess

import (
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// Checks the call and struct layout with a program that needs no permission.
func TestShellExecuteEx(t *testing.T) {
	const seeMaskFlagNoUI = 0x00000400
	utf16 := func(s string) *uint16 {
		p, err := windows.UTF16PtrFromString(s)
		require.NoError(t, err)
		return p
	}
	info := shellExecuteInfo{
		fMask:        seeMaskNoCloseProcess | seeMaskNoAsync | seeMaskFlagNoUI,
		lpFile:       utf16("cmd.exe"),
		lpParameters: utf16("/c exit 7"),
		nShow:        windows.SW_HIDE,
	}
	info.cbSize = uint32(unsafe.Sizeof(info))
	require.NoError(t, shellExecuteEx(&info))
	defer windows.CloseHandle(info.hProcess)
	event, err := windows.WaitForSingleObject(info.hProcess, 10_000)
	require.NoError(t, err)
	require.EqualValues(t, windows.WAIT_OBJECT_0, event)
	var code uint32
	require.NoError(t, windows.GetExitCodeProcess(info.hProcess, &code))
	require.EqualValues(t, 7, code)

	info.lpFile = utf16(`C:\ta-does-not-exist.exe`)
	require.ErrorIs(t, shellExecuteEx(&info), windows.ERROR_FILE_NOT_FOUND)
}
