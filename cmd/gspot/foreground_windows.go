package main

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Only allow a replay of the foreground game. Query its executable name
// without reading the contents of the window.
func foregroundAlbion() windows.HWND {
	hwnd := windows.GetForegroundWindow()
	if hwnd == 0 {
		return 0
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
		return 0
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(process)
	var name [1024]uint16
	n := uint32(len(name))
	if err := windows.QueryFullProcessImageName(process, 0, &name[0], &n); err != nil ||
		!strings.EqualFold(filepath.Base(windows.UTF16ToString(name[:n])), "Albion-Online.exe") {
		return 0
	}
	return hwnd
}
