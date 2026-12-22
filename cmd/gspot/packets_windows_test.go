package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMissingPacketReader(t *testing.T) {
	_, err := runPacketReader(t.Context(), filepath.Join(t.TempDir(), "missing.exe"), "Kahuna")
	if err == nil || !strings.Contains(err.Error(), "capture folder") {
		t.Fatal("missing packet reader not explained", err)
	}
}

func TestReaderStartupFailureLeavesCaptureOff(t *testing.T) {
	for _, first := range []packetEvent{{Type: "error", Message: "Npcap unavailable"}, {Type: "traffic"}, {}} {
		ch := make(chan packetEvent, 1)
		if first.Type != "" {
			ch <- first
		}
		close(ch)
		var session context.Context
		a := app{state: state{CaptureMode: detectOnly, Settings: settings{Player: "Kahuna", Folder: t.TempDir()}},
			openPackets: func(ctx context.Context, player string) (<-chan packetEvent, error) { session = ctx; return ch, nil }}
		if !a.restoreCapture() || a.CaptureMode != "" || a.stopCapture != nil || session.Err() == nil || !strings.Contains(a.capture.Warning, first.failure().Error()) {
			t.Fatalf("startup failure not reflected on dashboard: %+v", a.capture)
		}
	}
}

func TestReaderExitStopsAndPersistsOff(t *testing.T) {
	ch := make(chan packetEvent, 3)
	ch <- packetEvent{Type: "ready", Listening: true}
	ch <- packetEvent{Type: "traffic", At: time.Now().UnixMilli()}
	saved := make(chan string, 2)
	a := app{state: state{Settings: settings{Player: "Kahuna", Folder: t.TempDir()}},
		openPackets: func(ctx context.Context, player string) (<-chan packetEvent, error) { return ch, nil },
		saveState:   func(s *state) error { saved <- s.CaptureMode; return nil }}
	if w := request(&a, "POST", "/capture", map[string]string{"captureMode": "test"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if mode := <-saved; mode != detectOnly {
		t.Fatal(mode)
	}
	close(ch)
	select {
	case mode := <-saved:
		if mode != "" {
			t.Fatal("reader failed with capture still enabled", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no failure reported on reader exit")
	}
	w := request(&a, "GET", "/status", nil)
	var status struct {
		CaptureMode string
		Capture     captureStatus
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.CaptureMode != "" || status.Capture.Listening || !strings.Contains(status.Capture.Warning, "reader stopped") {
		t.Fatal("stale packet reader state", err, status)
	}
}
