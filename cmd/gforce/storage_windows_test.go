package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.dpapi")
	var s state
	if err := s.load(path); err != nil || s.Live || s.Settings.Player != "Kahuna" {
		t.Fatal("unsafe first run", s, err)
	}
	s.Settings.Token = "test-discord-secret"
	s.Google.Refresh = "test-google-refresh"
	s.Clips = []*clip{{recording: recording{Name: "Fight.DVR.mp4", Phase: "ready"}, Session: "test-yt-session"}}
	for range 2 {
		if err := s.save(path); err != nil {
			user, userErr := windows.GetCurrentProcessToken().GetTokenUser()
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && userErr == nil {
				key, profileErr := registry.OpenKey(registry.USERS, user.User.Sid.String(), registry.READ)
				if errors.Is(profileErr, registry.ErrNotExist) {
					t.Skip("Windows has not loaded this account's profile for DPAPI")
				}
				if profileErr == nil {
					key.Close()
				}
			}
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("test-")) {
		t.Fatal("unencrypted state", err)
	}
	var got state
	if err := got.load(path); err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("read back: %#v %v", got, err)
	}
	data[len(data)-1] ^= 0xff
	if _, err := protect(data, false); err == nil {
		t.Fatal("corrupt state was accepted")
	}
}
