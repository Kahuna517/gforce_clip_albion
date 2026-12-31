package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestProfileRenamePreservesStateAndTrims(t *testing.T) {
	for _, name := range []string{"GFrapsClipAlbion", "GForceClipAlbion"} {
		t.Run(name, func(t *testing.T) { testProfileRename(t, name) })
	}
}

func testProfileRename(t *testing.T, name string) {
	root := t.TempDir()
	old := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(old, "trims"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"state.dpapi", "trims/clip.mp4"} {
		if err := os.WriteFile(filepath.Join(old, file), []byte(file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		dir, err := prepareProfile(root)
		if err != nil || dir != filepath.Join(root, "GSpotClipAlbion") {
			t.Fatal(dir, err)
		}
		for _, file := range []string{"state.dpapi", "trims/clip.mp4"} {
			if b, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(b) != file {
				t.Fatal("changed profile", file, err)
			}
		}
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old profile still active")
	}
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "state.dpapi"), []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	dir, err := prepareProfile(root)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "state.dpapi")); err != nil || string(data) != "state.dpapi" {
		t.Fatal("overwrote current profile")
	}
}

func TestFirstGSpotProfile(t *testing.T) {
	if _, err := prepareProfile(""); err == nil {
		t.Fatal("used the working directory for a profile")
	}
	dir, err := prepareProfile(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("expected an empty profile", err)
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.dpapi")
	var s state
	if err := s.load(path); err != nil || s.Live || s.PreferThread || s.Settings.Player != "" || s.postKillDelay().Seconds() != 15 || s.MinPvPFame != 0 {
		t.Fatal("unsafe first run", s, err)
	}
	if s.AutoPost.enabled() || !s.AutoPost.Kills || s.AutoPost.Assists || s.Language != "en" {
		t.Fatal("unsafe automatic sharing defaults")
	}
	s.Language = "ru"
	s.Settings.Folder, s.Settings.Player = t.TempDir(), "Kahuna"
	s.Live = true
	s.AutoPost = autoPostSettings{Assists: true, AssistsSince: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	s.Settings.Token = "test-discord-secret"
	s.PostKillSeconds = 21
	s.MinPvPFame = 100000
	s.PreferThread = true
	s.Google.Refresh = "test-google-refresh"
	s.Cloud = cloudinaryKeys{"test-cloud", "test-key", "test-secret"}
	s.UseCloudinary = true
	s.Clips = []*clip{{recording: recording{Name: "Fight.DVR.mp4", Phase: "ready", PostAsThread: true}, Session: "test-yt-session"}}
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
