package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupChecksOnlyReadStatus(t *testing.T) {
	a := testPostApp()
	a.Settings.Token = "test-discord-private"
	a.saveState = func(*state) error { t.Fatal("check edited the profile"); return nil }
	a.CaptureMode, a.PostKillSeconds = autoSave, 12
	t.Setenv("PATH", t.TempDir())
	calls := 0
	overlay := replayEnabled
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.URL.String() != nvidiaURL || r.Header.Get("Mcp-Name") != "nvapp_overlay_get_status" {
			t.Fatal("check must use only the local NVIDIA status command", r.URL)
		}
		calls++
		return response(200, overlay)
	})
	r := httptest.NewRequest("POST", origin+"/setup-checks", nil)
	r.Header.Set("Origin", "https://example.com")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 403 || calls != 0 {
		t.Fatal("foreign page triggered a check")
	}
	for _, tc := range []struct{ input, want string }{
		{replayEnabled, "on"}, {replayDisabled, "off"}, {`{"id":1,"error":{"message":"private response"}}`, "unavailable"},
	} {
		overlay = tc.input
		w := request(a, "POST", "/setup-checks", nil)
		var checks setupChecks
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &checks) != nil || checks.Replay != tc.want || checks.FFmpeg {
			t.Fatal("unexpected checks", w.Body)
		}
		if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "test-refresh") {
			t.Fatal("settings or an internal error leaked", w.Body)
		}
	}
	if calls != 3 || a.CaptureMode != autoSave || a.PostKillSeconds != 12 || !a.Live {
		t.Fatal("checks affected the active profile")
	}
}

func TestSetupFolderBeforeDiscord(t *testing.T) {
	a := &app{}
	a.saveState = func(*state) error { t.Fatal("folder validation saved settings"); return nil }
	mockHTTP(t, func(r *http.Request) *http.Response { t.Fatalf("folder check contacted %s", r.Host); return nil })
	dir := t.TempDir()
	path := filepath.Join(dir, "recording.mp4")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		folder, player string
		want           int
	}{
		{dir, "", 400}, {dir, "  ", 400}, {dir, "Player\nName", 400},
		{"relative", "Name", 400}, {path, "Name", 400}, {filepath.Join(dir, "gone"), "Name", 400},
		{dir, "Плеер", 200}, {` "` + dir + `" `, " Example ", 200},
	} {
		w := request(a, "POST", "/check-folder", map[string]string{"folder": tc.folder, "player": tc.player})
		if w.Code != tc.want || a.Settings != (settings{}) || len(a.Clips) != 0 {
			t.Fatalf("%v %d %s", tc, w.Code, w.Body)
		}
	}
	a.Language = "ru"
	if w := request(a, "POST", "/check-folder", map[string]string{"folder": dir}); !strings.Contains(w.Body.String(), "имя своего персонажа") {
		t.Fatal("missing translated validation", w.Body)
	}
}

func TestSetupSignInReturnsToGuide(t *testing.T) {
	a := &app{saveState: func(*state) error { return nil }}
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host != "oauth2.googleapis.com" || r.URL.Path != "/token" {
			t.Fatal("setup made an unexpected request", r.URL)
		}
		return response(200, `{"refresh_token":"test-refresh","access_token":"test-access"}`)
	})
	start := func(guide bool) string {
		w := request(a, "POST", "/youtube", map[string]any{"installed": youtube{ID: "test-id", Secret: "test-secret"}, "fromGuide": guide})
		if w.Code != 200 || a.login.Callback != origin || a.login.State == "" || strings.Contains(w.Body.String(), "test-secret") {
			t.Fatal("incorrect Google sign-in", w.Body)
		}
		return "/?state=" + a.login.State
	}
	for _, guide := range []bool{true, false} {
		suffix := ""
		if guide {
			suffix = "&setup=youtube"
		}
		if w := request(a, "GET", start(guide)+"&error=access_denied", nil); w.Code != 303 || w.Header().Get("Location") != "/?youtube=cancelled"+suffix {
			t.Fatal("wrong return on cancel", w.Code, w.Header())
		}
		if w := request(a, "GET", start(guide)+"&code=sample", nil); w.Code != 303 || w.Header().Get("Location") != "/?youtube=connected"+suffix {
			t.Fatal("wrong return on success", w.Code, w.Header())
		}
		if a.Live || a.AutoPost.enabled() || a.Google.Refresh == "" {
			t.Fatal("connecting should leave sharing off")
		}
	}
}

func TestSetupDoesNotPreselectPlayer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.dpapi")
	old := state{Settings: settings{Player: "Kahuna"}, Language: "ru"}
	if err := old.save(path); err != nil {
		t.Fatal(err)
	}
	var s state
	if err := s.load(path); err != nil || s.Language != "ru" || s.Settings.Player != "" || s.Live {
		t.Fatal("old, unconfigured profile kept its placeholder or lost language", s, err)
	}
}
