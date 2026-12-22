package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Keep the menu, icon resource and message loop testable on a Windows desktop
// without Explorer. Do not register a real tray icon or launch a browser.
func testTray(t *testing.T, open func()) *tray {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	tr := &tray{open: open}
	t.Cleanup(tr.close)
	if err := tr.init(); err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestTrayResourceAndMenu(t *testing.T) {
	tr := testTray(t, func() {})
	if tr.data.icon == 0 || !trayRunning() || windows.UTF16ToString(tr.data.tip[:]) != trayName || tr.data.version != 4 {
		t.Fatal("tray window, tooltip or application icon missing")
	}
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(tr.data.window); visible != 0 {
		t.Fatal("tray window should be invisible")
	}
	if count, _, _ := user32.NewProc("GetMenuItemCount").Call(tr.menu); count != 2 {
		t.Fatal("unexpected menu size", count)
	}
	for id, expected := range map[uintptr]string{menuDashboard: "Open dashboard", menuExit: "Exit GSpot"} {
		var label [64]uint16
		user32.NewProc("GetMenuStringW").Call(tr.menu, id, uintptr(unsafe.Pointer(&label[0])), uintptr(len(label)), 0)
		if got := windows.UTF16ToString(label[:]); got != expected {
			t.Errorf("menu item %d is %q, want %q", id, got, expected)
		}
	}
}

func TestTrayFollowsDashboardLanguage(t *testing.T) {
	a := &app{saveState: func(*state) error { return nil }}
	tr := testTray(t, func() {})
	tr.language = a.language
	for _, tc := range []struct{ lang, open, exit string }{
		{"ru", "Открыть панель", "Выйти из GSpot"},
		{"en", "Open dashboard", "Exit GSpot"},
	} {
		r := request(a, "POST", "/language", map[string]string{"language": tc.lang})
		if r.Code != 200 {
			t.Fatal(r.Body)
		}
		if err := tr.syncMenu(); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[uintptr]string{menuDashboard: tc.open, menuExit: tc.exit} {
			var label [64]uint16
			user32.NewProc("GetMenuStringW").Call(tr.menu, id, uintptr(unsafe.Pointer(&label[0])), uintptr(len(label)), 0)
			if got := windows.UTF16ToString(label[:]); got != want {
				t.Fatalf("tray %d: %q, want %q", id, got, want)
			}
		}
	}
}

func TestTrayActivationAndExit(t *testing.T) {
	opened := 0
	tr := testTray(t, func() { opened++ })
	tr.selectItem(menuDashboard)
	for _, event := range []uintptr{ninSelect, ninKeySelect} {
		if ok, _, err := postMessage.Call(tr.data.window, wmTray, 0, uintptr(tr.data.id)<<16|event); ok == 0 {
			t.Fatal(err)
		}
	}
	tr.selectItem(menuExit)
	if err := tr.loop(); err != nil || opened != 3 {
		t.Fatal("menu, mouse and keyboard activation", opened, err)
	}
}

func TestTrayServesDashboardUntilQuit(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(t.Context())
	a := app{state: state{CaptureMode: detectOnly}, stopCapture: cancel}
	url := "http://" + listener.Addr().String() + "/"
	tr := testTray(t, func() {
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = address
		client := &http.Client{Timeout: 2 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != http.StatusOK || !strings.Contains(string(body), "Replay queue") {
			t.Fatal("dashboard not ready at startup", err, res.Status)
		}
	})
	if ok, _, err := postMessage.Call(tr.data.window, wmClose, 0, 0); ok == 0 {
		t.Fatal(err)
	}
	if err := a.serve(listener, tr); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(ctx.Err(), context.Canceled) || a.CaptureMode != detectOnly {
		t.Fatal("quitting must stop detection and preserve the next launch setting")
	}
	if err := listener.Close(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("server kept the port open", err)
	}
}
