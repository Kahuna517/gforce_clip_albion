package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gspot/internal/replay"
)

const sampleMessage = `{"id":"1234","timestamp":"2026-12-20T17:14:00Z","author":{"id":"55","bot":true},"embeds":[{"url":"https://killboard-1.com/eu/event/475299809"},{"url":"https://killboard-1.com"}]}`
const sampleEvent = `{"EventId":475299809,"TimeStamp":"2026-12-20T17:09:41.760677100Z","Type":"KILL","Killer":{"Name":"Kahuna"},"Victim":{"Name":"BnKaramT"},"Participants":[{"Name":"Kahuna"},{"Name":"DaunVAtake"}]}`

type transport func(*http.Request) *http.Response

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r), nil
}

func mockHTTP(t *testing.T, f transport) {
	t.Helper()
	prev := client.Transport
	client.Transport = f
	t.Cleanup(func() { client.Transport = prev })
}

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: fmt.Sprintf("%d %s", code, http.StatusText(code)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func request(a *app, method, path string, body any) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, origin+path, jsonBody(body))
	r.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func TestWorkflowWithReplyPermissionFailure(t *testing.T) {
	dir := t.TempDir()
	var stored []byte
	a := &app{cache: make(map[int64]replay.Event), saveState: func(s *state) error {
		var err error
		stored, err = json.Marshal(s)
		return err
	}}
	starts, uploads, replies := 0, 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "discord.com" && r.Header.Get("Authorization") != "Bot test-discord-token" {
			t.Fatal("wrong bot authorization")
		}
		switch r.Method + " " + r.Host + r.URL.Path {
		case "GET discord.com/api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "GET discord.com/api/v10/channels/44/messages":
			return response(200, "["+sampleMessage+"]")
		case "GET gameinfo-ams.albiononline.com/api/gameinfo/events/475299809":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("bot credentials sent to Albion")
			}
			return response(200, sampleEvent)
		case "POST oauth2.googleapis.com/token":
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "test-refresh" {
				t.Fatal("invalid refresh")
			}
			return response(200, `{"access_token":"test-access"}`)
		case "POST www.googleapis.com/upload/youtube/v3/videos":
			body, _ := io.ReadAll(r.Body)
			if r.URL.Query().Get("notifySubscribers") != "false" || r.Header.Get("Authorization") != "Bearer test-access" || !bytes.Contains(body, []byte(`"privacyStatus":"unlisted"`)) || !bytes.Contains(body, []byte("475299809")) {
				t.Fatal("incorrect video metadata", string(body))
			}
			starts++
			res := response(200, "")
			res.Header.Set("Location", "https://www.googleapis.com/upload/session?upload_id=test-private")
			return res
		case "PUT www.googleapis.com/upload/session":
			if !bytes.Contains(stored, []byte("test-private")) || r.Header.Get("Content-Range") != "bytes 0-35/36" {
				t.Fatal("session not persisted or wrong byte range")
			}
			video, _ := io.ReadAll(r.Body)
			if len(video) != 36 {
				t.Fatal("wrong video size")
			}
			uploads++
			return response(201, `{"id":"abc123xyz00","status":{"privacyStatus":"unlisted","uploadStatus":"uploaded"}}`)
		case "POST discord.com/api/v10/channels/44/messages":
			if !bytes.Contains(stored, []byte("abc123xyz00")) || bytes.Contains(stored, []byte("test-private")) {
				t.Fatal("video not saved before Discord reply")
			}
			body, _ := io.ReadAll(r.Body)
			for _, required := range []string{`"content":"https://youtu.be/abc123xyz00"`, `"message_id":"1234"`, `"fail_if_not_exists":true`, `"parse":[]`, `"replied_user":false`, `"enforce_nonce":true`, `"nonce":"clip-1234"`} {
				if !strings.Contains(string(body), required) {
					t.Fatalf("missing %s from %s", required, body)
				}
			}
			replies++
			if replies == 1 {
				return response(403, "")
			}
			return response(200, `{"id":"9999"}`)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil
		}
	})
	w := request(a, "POST", "/settings", map[string]string{
		"folder": dir, "player": "Kahuna", "example": "https://discord.com/channels/11/44/1234", "token": "test-discord-token",
	})
	if w.Code != 200 || a.Settings.Author != "55" || a.Settings.Sample != "Kahuna → BnKaramT" || a.Live {
		t.Fatal("setup", w.Body)
	}
	if r := request(a, "POST", "/mode", map[string]bool{"Live": true}); r.Code != 400 || a.Live {
		t.Fatal("enabled without YouTube")
	}
	a.Google = youtube{"test-id", "test-secret", "test-refresh"}
	a.since = endTime.Add(-time.Hour)
	movie(t, dir, "preview.DVR.mp4")
	a.scan(endTime.Add(time.Minute))
	a.poll(t.Context(), endTime.Add(settle))
	a.publishNext(t.Context())
	if len(a.Clips) != 1 || a.Clips[0].Phase != "preview" || starts != 0 || replies != 0 {
		t.Fatal("preview published")
	}
	if r := request(a, "POST", "/mode", map[string]bool{"Live": true}); r.Code != 200 || !a.Live {
		t.Fatal("could not enable")
	}
	a.since = endTime.Add(-time.Hour)
	movie(t, dir, "new.DVR.mp4")
	a.scan(endTime.Add(time.Minute))
	a.poll(t.Context(), endTime.Add(settle))
	a.publishNext(t.Context())
	if len(a.Clips) != 2 || a.Clips[1].Phase != "choose" || starts != 0 || uploads != 0 || replies != 0 {
		t.Fatal("a single match bypassed review")
	}
	if r := request(a, "POST", "/choose", map[string]any{"id": a.Clips[1].ID, "event": 475299809, "cut": cut{0, 20000}, "title": a.Clips[1].Kills[0].Title}); r.Code != 200 {
		t.Fatal(r.Body)
	}
	a.publishNext(t.Context())
	if len(a.Clips) != 2 || a.Clips[1].Phase != "failed" || a.Clips[1].Video != "abc123xyz00" {
		t.Fatal("failed reply state", a.Clips)
	}
	var restored state
	if err := json.Unmarshal(stored, &restored); err != nil {
		t.Fatal(err)
	}
	a.state = restored
	if r := request(a, "POST", "/choose", map[string]any{"id": a.Clips[1].ID, "event": 475299809}); r.Code != 200 {
		t.Fatal(r.Body)
	}
	a.publishNext(t.Context())
	a.publishNext(t.Context())
	if starts != 1 || uploads != 1 || replies != 2 || a.Clips[1].Phase != "shared" {
		t.Fatal("duplicate upload or missed reply", starts, uploads, replies)
	}
}

func TestChangeDiscordChannelKeepsCapture(t *testing.T) {
	a := testPostApp()
	a.Settings.Folder = t.TempDir()
	a.Settings.Example = "https://discord.com/channels/11/44/1000"
	a.Settings.Token = "test-token"
	a.CaptureMode = autoSave
	a.capture.Linked = true
	a.stopCapture = func() { t.Fatal("channel change stopped the capture reader") }
	a.setAutoPost(true, true, false, endTime)
	a.Clips = []*clip{waiting("pending")}
	old := a.Settings
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.Host + r.URL.Path {
		case "GET discord.com/api/v10/channels/88/messages/1234":
			return response(403, "")
		case "GET discord.com/api/v10/channels/77/messages/1234":
			if r.Header.Get("Authorization") != "Bot test-token" {
				t.Fatal("saved bot token was not reused")
			}
			return response(200, sampleMessage)
		case "GET gameinfo-ams.albiononline.com/api/gameinfo/events/475299809":
			return response(200, sampleEvent)
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil
		}
	})
	input := map[string]string{
		"folder": old.Folder, "player": old.Player, "example": "https://discord.com/channels/11/88/1234",
	}
	if w := request(a, "POST", "/settings", input); w.Code != 400 || a.Settings != old || !a.AutoPost.enabled() {
		t.Fatal("settings changed while sharing was on", w.Body)
	}
	if w := request(a, "POST", "/mode", map[string]bool{"live": false}); w.Code != 200 || a.AutoPost.enabled() || a.Clips[0].Phase != "skipped" {
		t.Fatal("stop sharing did not disable auto-post and skip pending clips", w.Body)
	}
	if w := request(a, "POST", "/settings", input); w.Code != 400 || a.Settings != old || a.Live {
		t.Fatal("failed verification changed the channel or resumed sharing", w.Body)
	}
	input["example"] = "https://discord.com/channels/11/77/1234"
	if w := request(a, "POST", "/settings", input); w.Code != 200 || a.Settings.Channel != "77" || a.Settings.Token != old.Token {
		t.Fatal("channel change failed", w.Body)
	}
	if a.CaptureMode != autoSave || !a.capture.Linked || a.Live || a.AutoPost.enabled() {
		t.Fatal("channel change disturbed capture or resumed sharing")
	}
}

func TestPageAndCredentialIsolation(t *testing.T) {
	a := &app{state: state{
		Settings: settings{Token: "secret-discord"},
		Google:   youtube{"secret-client", "secret-google", "secret-refresh"},
		Clips:    []*clip{{Session: "secret-session"}},
	}}
	for _, path := range []string{"/", "/status"} {
		r := request(a, "GET", path, nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), "secret-") || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unsafe local response", path)
		}
	}
	for _, external := range []bool{false, true} {
		r := httptest.NewRequest("POST", origin+"/mode", strings.NewReader(`{"live":true}`))
		if external {
			r.Host = "external.example"
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("foreign request accepted")
		}
	}
}

func TestStopSharingInterruptsUpload(t *testing.T) {
	dir := t.TempDir()
	movie(t, dir, "active.DVR.mp4")
	a := app{state: state{Settings: settings{Folder: dir, Channel: "44", Author: "55"}, Live: true}, saveState: func(*state) error { return nil }}
	a.scan(endTime.Add(time.Minute))
	c := a.Clips[0]
	c.Phase = "ready"
	c.Cut = &cut{0, c.Duration.Milliseconds()}
	c.Kills = []replay.Kill{{ID: 475299809, Message: "1234", Time: endTime.Add(-8 * time.Second)}}
	c.Session = "https://www.googleapis.com/upload/resume"
	started := make(chan struct{})
	done := make(chan struct{})
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch {
		case r.Host == "discord.com" && r.Method == "GET":
			return response(200, sampleMessage)
		case r.Host == "oauth2.googleapis.com":
			return response(200, `{"access_token":"test-access"}`)
		case r.Method == "PUT":
			close(started)
			<-r.Context().Done()
			return response(503, "")
		}
		t.Errorf("unexpected publication: %s %s", r.Method, r.URL)
		return response(400, "")
	})
	go func() {
		defer close(done)
		a.publishNext(t.Context())
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("upload did not start")
	}
	if w := request(&a, "POST", "/mode", map[string]bool{"Live": false}); w.Code != 200 {
		t.Fatal(w.Body)
	}
	<-done
	if a.Live || c.Phase != "skipped" || a.active != "" {
		t.Fatal("upload did not stop", c)
	}
}

func TestLogin(t *testing.T) {
	a := &app{saveState: func(*state) error { return nil }}
	w := request(a, "POST", "/youtube", map[string]youtube{"installed": {ID: "abc", Secret: "client-secret"}})
	var target string
	if err := json.Unmarshal(w.Body.Bytes(), &target); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "accounts.google.com" || q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Get("scope") != "https://www.googleapis.com/auth/youtube.upload" || q.Get("redirect_uri") != origin || strings.Contains(target, "client-secret") {
		t.Fatal("invalid consent URL")
	}
	aVerifier := a.login.Verifier
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.URL.Host != "oauth2.googleapis.com" || r.FormValue("code_verifier") != aVerifier || r.FormValue("code") != "123" || r.FormValue("client_secret") != "client-secret" {
			t.Fatal("invalid exchange")
		}
		return response(200, `{"access_token":"aaa","refresh_token":"bbb"}`)
	})
	if w := request(a, "GET", "/?state=wrong&code=123", nil); w.Code != 400 {
		t.Fatal("accepted wrong state")
	}
	path := "/?state=" + q.Get("state") + "&code=123"
	if w := request(a, "GET", path, nil); w.Code != 303 || a.Google.Refresh != "bbb" || a.Live {
		t.Fatal("failed to connect", w.Body)
	}
	if w := request(a, "GET", path, nil); w.Code != 400 {
		t.Fatal("accepted callback twice")
	}
}
