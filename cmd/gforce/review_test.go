package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
)

func TestPlayerServesOnlyQueuedRecordingsWithSeeking(t *testing.T) {
	dir := t.TempDir()
	path := movie(t, dir, "Albion Online.DVR.mp4")
	a := &app{state: state{Settings: settings{Folder: dir}}, saveState: func(*state) error { return nil }}
	a.scan(endTime.Add(time.Minute))
	c := a.Clips[0]
	c.Phase = "shared"
	target := "/media?id=" + c.ID
	w := request(a, "HEAD", target, nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "video/mp4" || w.Header().Get("Content-Length") != "36" || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Header())
	}
	r := httptest.NewRequest("GET", origin+target, nil)
	r.Header.Set("Range", "bytes=4-7")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "moov" || w.Header().Get("Content-Range") != "bytes 4-7/36" ||
		w.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body, w.Header())
	}
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("foreign player request allowed")
	}
	for _, id := range []string{"", path, c.Name, "../other.mp4"} {
		if got := request(a, "GET", "/media?id="+url.QueryEscape(id), nil); got.Code != 404 {
			t.Fatal("accepted a path or missing ID", got.Code)
		}
	}
}

func TestCutApprovalRequiresCurrentMatchAndConnection(t *testing.T) {
	c := waiting("local")
	a := &app{state: state{Live: true, Clips: []*clip{c}}, connection: "original", saveState: func(*state) error { return nil }}
	a.match(endTime.Add(settle), []replay.Kill{{ID: 7, Time: endTime.Add(-5 * time.Second)}})
	approve := func(part *cut, connection string) int {
		return request(a, "POST", "/choose", map[string]any{"id": c.ID, "event": 7, "cut": part, "connection": connection, "title": "Test replay"}).Code
	}
	for _, bad := range []*cut{nil, {-1, 1000}, {0, 0}, {8000, 5000}, {7000, 20001}} {
		if approve(bad, "original") != 400 || c.Phase != "choose" || c.Cut != nil {
			t.Fatal("invalid selection accepted", bad)
		}
	}
	good := &cut{10150, 18150}
	if approve(good, "stale") != 400 || approve(good, "original") != 200 || approve(good, "original") != 400 {
		t.Fatal("stale or duplicate approval")
	}
	if c.Phase != "ready" || *c.Cut != *good || c.Duration != 20*time.Second || !c.End.Equal(endTime) {
		t.Fatal("approval changed original recording", c)
	}
}

func TestOldAutomaticUploadsNeedReviewAfterUpgrade(t *testing.T) {
	a := pendingUpload(t)
	c := a.Clips[0]
	c.Cut = nil
	if !a.restoreReviews(false) || c.Phase != "choose" || c.Session != "" || !strings.Contains(c.Error, "Studio") {
		t.Fatal("unreviewed upload carried over", c)
	}
	a.publishNext(t.Context())
	if err := a.choose(c.ID, c.Kills[0].ID, &cut{5000, 16000}, "Reviewed replay"); err != nil || a.restoreReviews(false) || c.Phase != "ready" {
		t.Fatal("approved edit lost on restart", c, err)
	}
}

func TestSwitchChannelOnlyReplacesCredentialsAfterConsent(t *testing.T) {
	a := pendingUpload(t)
	original := youtube{"saved-id", "private-secret", "private-refresh"}
	a.Google = original
	c := a.Clips[0]
	start := func() *httptest.ResponseRecorder { return request(a, "POST", "/switch", struct{}{}) }
	if got := start(); got.Code != 400 || a.login.State != "" {
		t.Fatal("switched with an upload queued")
	}
	c.Phase = "failed"
	openPicker := func() string {
		w := start()
		var target string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &target) != nil || strings.Contains(target, "private-") {
			t.Fatal("invalid channel picker", w.Code)
		}
		u, err := url.Parse(target)
		if err != nil || u.Host != "accounts.google.com" || u.Query().Get("client_id") != "saved-id" ||
			u.Query().Get("scope") != "https://www.googleapis.com/auth/youtube.upload" || u.Query().Get("prompt") != "select_account consent" {
			t.Fatal("unexpected permission or account picker")
		}
		return "/?state=" + u.Query().Get("state")
	}
	if got := request(a, "GET", openPicker()+"&error=access_denied", nil); got.Code != 303 || a.Google != original || c.Session == "" {
		t.Fatal("cancelled switch affected existing connection")
	}
	callback := openPicker() + "&code=ok"
	c.Phase = "ready"
	if got := request(a, "GET", callback, nil); got.Code != 409 || a.Google != original {
		t.Fatal("switch overtook a queued share")
	}
	c.Phase = "failed"
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host != "oauth2.googleapis.com" || r.FormValue("client_secret") != "private-secret" || r.FormValue("grant_type") != "authorization_code" {
			t.Fatal("unexpected request during switch")
		}
		if r.FormValue("code") != "ok" {
			return response(400, "")
		}
		return response(200, `{"access_token":"access","refresh_token":"new-refresh"}`)
	})
	if got := request(a, "GET", openPicker()+"&code=bad", nil); got.Code != 502 || a.Google != original || c.Session == "" {
		t.Fatal("failed switch replaced credentials")
	}
	if got := request(a, "GET", openPicker()+"&code=ok", nil); got.Code != 303 || a.Google.Refresh != "new-refresh" || a.connection == "" ||
		c.Session != "" || c.Phase != "choose" || c.Cut == nil {
		t.Fatal("new sign-in inherited a previous upload")
	}
}

func TestMissingFFmpegNeverUploadsOriginal(t *testing.T) {
	a := pendingUpload(t)
	a.trimDir = t.TempDir()
	c := a.Clips[0]
	c.Cut, c.Session = &cut{5000, 15000}, ""
	t.Setenv("PATH", t.TempDir())
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" || r.Host != "discord.com" {
			t.Fatal("attempted to upload without a cut")
		}
		return response(200, sampleMessage)
	})
	a.publishNext(t.Context())
	if c.Phase != "failed" || !strings.Contains(c.Error, "FFmpeg") || c.Session != "" {
		t.Fatal("missing tool did not stop upload", c)
	}
}

func TestMissingOrChangedCutRequiresManualRestart(t *testing.T) {
	for _, changed := range []bool{false, true} {
		a := pendingUpload(t)
		a.trimDir = t.TempDir()
		c := a.Clips[0]
		c.Cut, c.UploadHash = &cut{5000, 15000}, "previous-bytes"
		if changed {
			movie(t, a.trimDir, c.ID+".mp4")
		}
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Method != "GET" || r.Host != "discord.com" {
				t.Fatal("tried to resume a different file")
			}
			return response(200, sampleMessage)
		})
		a.publishNext(t.Context())
		a.publishNext(t.Context())
		if c.Phase != "failed" || c.Session != "" || c.UploadHash != "" || c.Error != errLostCut.Error() {
			t.Fatal("broken cut would retry automatically or reuse the wrong session", c)
		}
		if err := a.choose(c.ID, c.Kills[0].ID, nil, ""); err != nil || c.Phase != "ready" || !c.trimmed() {
			t.Fatal("manual retry lost the approved selection", err)
		}
	}
}

func TestTrimmedBytesSurviveInterruptedUpload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "NVIDIA test.DVR.mp4")
	data, err := exec.Command("ffmpeg.exe", "-nostdin", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-f", "lavfi", "-i", "sine=frequency=440",
		"-t", "3", "-c:v", "libx264", "-g", "90", "-c:a", "aac", path).CombinedOutput()
	if err != nil {
		t.Fatalf("FFmpeg test recording: %v %s", err, data)
	}
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored []byte
	a := &app{state: state{Live: true, Settings: settings{Folder: dir, Channel: "44", Author: "55"}}, trimDir: t.TempDir(),
		saveState: func(s *state) (err error) { stored, err = json.Marshal(s); return err }}
	a.scan(time.Now().Add(time.Minute))
	c := a.Clips[0]
	a.match(c.End.Add(settle), []replay.Kill{{ID: 475299809, Message: "1234", Time: c.End.Add(-1500 * time.Millisecond)}})
	if err := a.choose(c.ID, 475299809, &cut{1150, 2150}, "Kahuna's edited title"); err != nil {
		t.Fatal(err)
	}
	var sent []byte
	starts, puts, replies, size := 0, 0, 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "POST /token":
			return response(200, `{"access_token":"access"}`)
		case "POST /upload/youtube/v3/videos":
			starts++
			var body struct {
				Snippet struct{ Title, Description string }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Snippet.Title != "Kahuna's edited title" || body.Snippet.Description != "https://killboard-1.com/eu/event/475299809" {
				t.Fatal("wrong title or event in upload", body, err)
			}
			size, _ = strconv.Atoi(r.Header.Get("X-Upload-Content-Length"))
			res := response(200, "")
			res.Header.Set("Location", "https://www.googleapis.com/upload/test")
			return res
		case "PUT /upload/test":
			puts++
			switch puts {
			case 1:
				sent, _ = io.ReadAll(r.Body)
				d, err := replay.Duration(bytes.NewReader(sent), int64(len(sent)))
				if err != nil || (d-time.Second).Abs() > 40*time.Millisecond || len(sent) != size || bytes.Equal(sent, source) {
					t.Fatal("wrong video sent to YouTube", size, len(sent), d, err)
				}
				return response(503, "")
			case 2:
				if r.Header.Get("Content-Range") != fmt.Sprintf("bytes */%d", size) {
					t.Fatal("wrong resume size")
				}
				res := response(308, "")
				res.Header.Set("Range", "bytes=0-255")
				return res
			case 3:
				rest, _ := io.ReadAll(r.Body)
				if !bytes.Equal(rest, sent[256:]) {
					t.Fatal("different cut after restart")
				}
				return response(201, `{"id":"trimmed","status":{"privacyStatus":"unlisted","uploadStatus":"uploaded"}}`)
			}
		case "POST /api/v10/channels/44/messages":
			replies++
			return response(200, "{}")
		}
		t.Fatal("unexpected request", r.Method, r.URL.Path)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "retry" || c.UploadHash == "" || puts != 1 {
		t.Fatal("missing trim on retry", c)
	}
	var restored state
	if err := json.Unmarshal(stored, &restored); err != nil {
		t.Fatal(err)
	}
	a.state = restored
	c = a.Clips[0]
	if c.Kills[0].Title != "Kahuna's edited title" {
		t.Fatal("restart lost edited title")
	}
	cache := filepath.Join(a.trimDir, c.ID+".mp4")
	c.RetryAt = time.Time{}
	a.publishNext(t.Context())
	if c.Phase != "shared" || c.Video != "trimmed" || starts != 1 || replies != 1 || puts != 3 {
		t.Fatal("retry workflow", c)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("temporary cut left behind")
	}
	if original, err := os.ReadFile(path); err != nil || !bytes.Equal(original, source) {
		t.Fatal("original changed")
	}
}
