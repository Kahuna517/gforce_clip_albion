package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gspot/internal/update"
)

func TestDashboardChecksOnlyThePublicFeed(t *testing.T) {
	a := testPostApp()
	a.Settings.Token = "test-discord-private"
	a.CaptureMode, a.active = autoSave, "upload"
	a.saveState = func(*state) error { t.Fatal("update check edited the profile"); return nil }
	a.updates = nil
	if a.updates.Status().State != "disabled" {
		t.Fatal("development build should not self-update")
	}
	c, err := update.New(filepath.Join(t.TempDir(), "GSpot.exe"), "v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	a.updates = c
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	http.DefaultTransport = transport(func(r *http.Request) *http.Response {
		if r.URL.String() != "https://api.github.com/repos/Kahuna517/gforce_clip_albion/releases/latest" ||
			r.Header.Get("Authorization") != "" || r.Body != nil {
			t.Error("unexpected request or private data sent to GitHub")
		}
		return response(200, `{"tag_name":"v0.2.0","prerelease":false,"draft":false}`)
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitForCheck := func() {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for c.Status().State == "checking" && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		w := request(a, "GET", "/status", nil)
		var view struct{ Update update.Status }
		if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Update.Version != "v0.2.0" || view.Update.State != "current" {
			t.Fatal("missing update status", view)
		}
		if strings.Contains(w.Body.String(), "test-discord-private") || strings.Contains(w.Body.String(), "test-refresh") {
			t.Fatal("credentials in dashboard")
		}
	}
	waitForCheck()
	foreign := httptest.NewRequest("POST", origin+"/updates/check", strings.NewReader("{}"))
	foreign.Header.Set("Origin", "https://example.com")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, foreign)
	if w.Code != 403 {
		t.Fatal("foreign page could trigger an update check")
	}
	if w := request(a, "POST", "/updates/check", map[string]string{"url": "https://untrusted.invalid/update"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	waitForCheck()
	if a.CaptureMode != autoSave || a.active != "upload" || !a.Live {
		t.Fatal("checking for an update interrupted monitoring or sharing")
	}
}
