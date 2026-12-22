package main

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	perMonitorV2  = ^uintptr(3)
	trayClass     = "GSpotClipAlbion.Tray"
	trayName      = "GSpot · Albion Online EU"
	trayIconID    = 32512  // GROUP_ICON in icon_windows_amd64.syso
	wmTray        = 0x8001 // WM_APP + 1
	wmClose       = 0x0010
	wmContextMenu = 0x007b
	ninSelect     = 0x0400
	ninKeySelect  = 0x0401
	menuDashboard = 1
	menuExit      = 2
)

var (
	user32                = windows.NewLazySystemDLL("user32.dll")
	setThreadDPI          = user32.NewProc("SetThreadDpiAwarenessContext")
	shellNotifyIcon       = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	findWindow            = user32.NewProc("FindWindowW")
	registerWindowMessage = user32.NewProc("RegisterWindowMessageW")
	registerClass         = user32.NewProc("RegisterClassW")
	unregisterClass       = user32.NewProc("UnregisterClassW")
	createWindow          = user32.NewProc("CreateWindowExW")
	destroyWindow         = user32.NewProc("DestroyWindow")
	defWindowProc         = user32.NewProc("DefWindowProcW")
	getMessage            = user32.NewProc("GetMessageW")
	dispatchMessage       = user32.NewProc("DispatchMessageW")
	postMessage           = user32.NewProc("PostMessageW")
	postQuitMessage       = user32.NewProc("PostQuitMessage")
	getWindowDPI          = user32.NewProc("GetDpiForWindow")
	getMetricsForDPI      = user32.NewProc("GetSystemMetricsForDpi")
	loadImage             = user32.NewProc("LoadImageW")
	destroyIcon           = user32.NewProc("DestroyIcon")
	createPopupMenu       = user32.NewProc("CreatePopupMenu")
	appendMenu            = user32.NewProc("AppendMenuW")
	destroyMenu           = user32.NewProc("DestroyMenu")
	trackPopupMenu        = user32.NewProc("TrackPopupMenu")
	setForegroundWindow   = user32.NewProc("SetForegroundWindow")
)

// Win32 WNDCLASSW, MSG and NOTIFYICONDATAW.
type windowClass struct {
	style                    uint32
	proc                     uintptr
	classExtra, windowExtra  int32
	instance                 windows.Handle
	icon, cursor, background uintptr
	menu, name               *uint16
}

type windowMessage struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type notifyIconData struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloonIcon         uintptr
}

type tray struct {
	instance       windows.Handle
	atom, menu     uintptr
	taskbarCreated uint32
	data           notifyIconData
	open           func()
	language       func() string
	menuLanguage   string
	err            error
}

func fatalError(err error) {
	windows.MessageBox(0, windows.StringToUTF16Ptr(err.Error()), windows.StringToUTF16Ptr(trayName), windows.MB_ICONERROR)
	os.Exit(1)
}

func openDashboard() {
	if err := windows.ShellExecute(0, nil, windows.StringToUTF16Ptr(origin), nil, nil, windows.SW_SHOWNORMAL); err != nil {
		windows.MessageBox(0, windows.StringToUTF16Ptr("Open "+origin+" in your browser to view GSpot."), windows.StringToUTF16Ptr(trayName), windows.MB_ICONWARNING)
	}
}

func trayRunning() bool {
	hwnd, _, _ := findWindow.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(trayClass))), 0)
	return hwnd != 0
}

// Create, pump and destroy the hidden window on the same OS thread. A hidden
// top-level window receives TaskbarCreated when Windows Explorer restarts.
func (t *tray) init() error {
	prev, _, _ := setThreadDPI.Call(perMonitorV2)
	if prev == 0 {
		return errors.New("cannot determine the display scale for the GSpot tray icon")
	}
	defer setThreadDPI.Call(prev)
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &t.instance); err != nil {
		return err
	}
	created, _, err := registerWindowMessage.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("TaskbarCreated"))))
	if created == 0 {
		return fmt.Errorf("register taskbar message: %w", err)
	}
	t.taskbarCreated = uint32(created)
	class := windowClass{instance: t.instance, name: windows.StringToUTF16Ptr(trayClass), proc: windows.NewCallback(t.windowProc)}
	t.atom, _, err = registerClass.Call(uintptr(unsafe.Pointer(&class)))
	if t.atom == 0 {
		return fmt.Errorf("register GSpot window: %w", err)
	}
	const wsPopup = 0x80000000
	t.data.window, _, err = createWindow.Call(0, t.atom, 0, wsPopup, 0, 0, 0, 0, 0, 0, uintptr(t.instance), 0)
	if t.data.window == 0 {
		return fmt.Errorf("create GSpot tray window: %w", err)
	}

	if err := t.syncMenu(); err != nil {
		return err
	}
	const smCXSmallIcon, imageIcon = 49, 1
	dpi, _, _ := getWindowDPI.Call(t.data.window)
	size, _, _ := getMetricsForDPI.Call(smCXSmallIcon, dpi)
	t.data.icon, _, err = loadImage.Call(uintptr(t.instance), trayIconID, imageIcon, size, size, 0)
	if t.data.icon == 0 {
		return fmt.Errorf("load GSpot icon: %w", err)
	}
	t.data.size = uint32(unsafe.Sizeof(t.data))
	t.data.id, t.data.callback, t.data.version = 1, wmTray, 4
	t.data.flags = 0x01 | 0x02 | 0x04 | 0x80 // NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP
	copy(t.data.tip[:], windows.StringToUTF16(trayName))
	return nil
}

// Create and replace menus only on the tray's Windows message thread.
func (t *tray) syncMenu() error {
	lang := "en"
	if t.language != nil {
		lang = t.language()
	}
	if t.menu != 0 && lang == t.menuLanguage {
		return nil
	}
	menu, _, err := createPopupMenu.Call()
	if menu == 0 {
		return fmt.Errorf("create GSpot menu: %w", err)
	}
	for _, item := range []struct {
		id    uintptr
		label string
	}{{menuDashboard, "Open dashboard"}, {menuExit, "Exit GSpot"}} {
		label := windows.StringToUTF16Ptr(uiMessage(lang, item.label))
		if ok, _, err := appendMenu.Call(menu, 0, item.id, uintptr(unsafe.Pointer(label))); ok == 0 {
			destroyMenu.Call(menu)
			return fmt.Errorf("add GSpot menu item: %w", err)
		}
	}
	if t.menu != 0 {
		destroyMenu.Call(t.menu)
	}
	t.menu, t.menuLanguage = menu, lang
	return nil
}

func (t *tray) notify(action uintptr) bool {
	ok, _, _ := shellNotifyIcon.Call(action, uintptr(unsafe.Pointer(&t.data)))
	return ok != 0
}

func (t *tray) addIcon() error {
	const nimAdd, nimSetVersion = 0, 4
	if !t.notify(nimAdd) || !t.notify(nimSetVersion) {
		return errors.New("Windows could not add the GSpot tray icon. Check that Windows Explorer is running")
	}
	return nil
}

func (t *tray) close() {
	if t.data.window != 0 {
		t.notify(2) // NIM_DELETE
		destroyWindow.Call(t.data.window)
	}
	if t.data.icon != 0 {
		destroyIcon.Call(t.data.icon)
	}
	if t.menu != 0 {
		destroyMenu.Call(t.menu)
	}
	if t.atom != 0 {
		unregisterClass.Call(t.atom, uintptr(t.instance))
	}
}

func (t *tray) popup(point uintptr) {
	if t.err = t.syncMenu(); t.err != nil {
		postQuitMessage.Call(0)
		return
	}
	// Version 4 supplies signed screen coordinates, including on monitors to the left.
	x, y := int16(point), int16(point>>16)
	const flags = 0x02 | 0x80 | 0x100 // TPM_RIGHTBUTTON | TPM_NONOTIFY | TPM_RETURNCMD
	setForegroundWindow.Call(t.data.window)
	command, _, _ := trackPopupMenu.Call(t.menu, flags, uintptr(x), uintptr(y), 0, t.data.window, 0)
	postMessage.Call(t.data.window, 0, 0, 0) // WM_NULL lets a dismissed menu close on the next click.
	t.selectItem(command)
}

func (t *tray) selectItem(command uintptr) {
	switch command {
	case menuDashboard:
		t.open()
	case menuExit:
		postQuitMessage.Call(0)
	default:
		t.notify(3) // NIM_SETFOCUS after Esc
	}
}

func (t *tray) windowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTray:
		switch uint16(lParam) {
		case ninSelect, ninKeySelect:
			t.open()
		case wmContextMenu:
			t.popup(wParam)
		}
	case t.taskbarCreated:
		if t.err = t.addIcon(); t.err != nil {
			postQuitMessage.Call(0)
		}
	case wmClose:
		postQuitMessage.Call(0)
	default:
		result, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wParam, lParam)
		return result
	}
	return 0
}

func (t *tray) loop() error {
	var msg windowMessage
	for {
		result, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int32(result) {
		case -1:
			return fmt.Errorf("read tray message: %w", err)
		case 0:
			return t.err
		}
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
