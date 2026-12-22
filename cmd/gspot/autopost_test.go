package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gspot/internal/replay"
)

func testPostApp() *app {
	return &app{state: state{Live: true, Settings: settings{Player: "Kahuna", Channel: "44", Author: "55"}, Google: youtube{Refresh: "test-refresh"}},
		cache: make(map[int64]replay.Event), connection: "test-channel", saveState: func(*state) error { return nil }}
}

func testPostEvent(role string) replay.Kill {
	return replay.Kill{ID: 475299809, Message: "1234", Killer: "Kahuna", Victim: "Enemy", Role: role, Time: endTime.Add(-8 * time.Second), Silver: 318912}
}

func TestAutoPostSettings(t *testing.T) {
	a := testPostApp()
	var saved []byte
	a.saveState = func(s *state) (err error) { saved, err = json.Marshal(s); return err }
	change := func(enable, kills, assists bool, connection string) int {
		return request(a, "POST", "/auto-post", map[string]any{"autoPost": enable, "autoKills": kills, "autoAssists": assists, "connection": connection, "confirmed": true}).Code
	}
	const ch = "test-channel"
	if a.AutoPost.enabled() || change(true, false, false, ch) != 400 || change(true, true, false, "stale") != 400 {
		t.Fatal("invalid activation allowed")
	}
	a.Live = false
	if change(true, true, false, ch) != 400 || a.AutoPost.enabled() {
		t.Fatal("enabled in preview")
	}
	a.Live = true
	a.Google.Refresh = ""
	if change(true, true, true, ch) != 400 {
		t.Fatal("enabled without YouTube")
	}
	a.Google.Refresh = "test-refresh"
	unconfirmed := map[string]any{"autoPost": true, "autoKills": true, "autoAssists": true, "connection": ch}
	if request(a, "POST", "/auto-post", unconfirmed).Code != 400 || a.AutoPost.enabled() {
		t.Fatal("stale tab turned auto-post on without confirmation")
	}
	if change(true, true, false, ch) != 200 {
		t.Fatal("could not enable auto-post")
	}
	first := a.AutoPost.KillsSince
	if first.IsZero() || a.AutoPost.Assists || !a.AutoPost.Kills {
		t.Fatal("wrong roles")
	}
	if r := request(a, "POST", "/auto-post", map[string]bool{"autoPost": false}); r.Code != 400 || !a.AutoPost.enabled() {
		t.Fatal("partial settings were applied")
	}
	if request(a, "POST", "/auto-post", unconfirmed).Code != 400 || a.AutoPost.Assists {
		t.Fatal("stale tab re-enabled assists without confirmation")
	}
	if change(true, true, true, ch) != 200 || first != a.AutoPost.KillsSince {
		t.Fatal("adding assists reset the kill setting")
	}
	var restored state
	if err := json.Unmarshal(saved, &restored); err != nil || !restored.AutoPost.enabled() || !restored.AutoPost.KillsSince.Equal(first) || restored.AutoPost.AssistsSince.IsZero() {
		t.Fatal("settings not persisted", err)
	}
	a.state = restored
	if a.restoreReviews(false) || !a.AutoPost.enabled() {
		t.Fatal("restart changed automatic posting")
	}
	if !a.restoreReviews(true) || a.AutoPost.enabled() {
		t.Fatal("new YouTube account inherited automatic posting")
	}
	if change(true, false, true, ch) != 200 {
		t.Fatal("could not enable assists")
	}
	a.setMode(false, endTime)
	a.setMode(true, endTime)
	if a.AutoPost.enabled() || !a.AutoPost.Assists || a.AutoPost.Kills {
		t.Fatal("stop sharing failed to disarm auto-post or forgot the role selection")
	}
}

func TestAutoPostFullReplayByRole(t *testing.T) {
	for _, tc := range []struct {
		name, role                        string
		enabled, kills, assists, expected bool
	}{
		{"off", "Kill", false, true, true, false},
		{"kills only", "Kill", true, true, false, true},
		{"assists only", "Assist", true, false, true, true},
		{"exclude assists", "Assist", true, true, false, false},
		{"exclude kills", "Kill", true, false, true, false},
		{"both kill", "Kill", true, true, true, true},
		{"both assist", "Assist", true, true, true, true},
		{"unknown role", "Other", true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testPostApp()
			c := waiting("automatic")
			c.Duration = 60433 * time.Millisecond
			c.PostKillSeconds = 12
			a.Clips = []*clip{c}
			a.PreferThread = true
			a.setAutoPost(tc.enabled, tc.kills, tc.assists, endTime.Add(-time.Minute))
			k := testPostEvent(tc.role)
			if a.match(endTime.Add(settle-1), []replay.Kill{k}) {
				t.Fatal("early share")
			}
			a.match(endTime.Add(settle), []replay.Kill{k})
			if !tc.expected {
				if c.Phase != "choose" || c.Automatic || c.Cut != nil {
					t.Fatal("expected manual review", c)
				}
				return
			}
			if c.Phase != "ready" || !c.Automatic || !c.PostAsThread || !c.validCut(c.Cut) || c.trimmed() || c.Cut.StartMS != 0 || c.Cut.EndMS != 60433 || c.Kills[0].Title != suggestedTitle(k) {
				t.Fatal("wrong automatic share", c)
			}
			a.PreferThread = false
			if !c.PostAsThread {
				t.Fatal("an existing share changed destination")
			}
		})
	}
}

func TestAutoPostNeverBackfillsOrGuesses(t *testing.T) {
	k := testPostEvent("Kill")
	for _, tc := range []string{"before opt-in", "at opt-in", "already waiting after re-enable", "role added later", "two matches", "overlap", "overlap not due", "bad title", "preview", "duplicate"} {
		t.Run(tc, func(t *testing.T) {
			a := testPostApp()
			c := waiting("clip")
			a.Clips = []*clip{c}
			start := endTime.Add(-time.Minute)
			a.setAutoPost(true, true, false, start)
			events := []replay.Kill{k}
			want := "choose"
			switch tc {
			case "before opt-in":
				a.AutoPost.KillsSince = endTime.Add(time.Nanosecond)
			case "at opt-in":
				a.AutoPost.KillsSince = endTime
			case "already waiting after re-enable":
				a.setAutoPost(false, true, false, endTime.Add(time.Second))
				a.setAutoPost(true, true, false, endTime.Add(2*time.Second))
			case "role added later":
				a.setAutoPost(true, true, true, endTime.Add(time.Second))
				events[0].Role = "Assist"
			case "two matches":
				second := testPostEvent("Assist")
				second.ID++
				events = append(events, second)
			case "overlap", "overlap not due":
				other := waiting("second")
				if tc == "overlap not due" {
					other.End = endTime.Add(5 * time.Second)
				}
				a.Clips = append(a.Clips, other)
			case "bad title":
				events[0].Killer = strings.Repeat("x", 130)
			case "preview":
				a.Live = false
				want = "preview"
			case "duplicate":
				other := waiting("shared")
				other.Phase, other.Kills = "shared", []replay.Kill{k}
				a.Clips = append(a.Clips, other)
				want = "duplicate"
			}
			a.match(endTime.Add(settle), events)
			a.match(endTime.Add(settle+time.Minute), events)
			if c.Phase != want || c.Cut != nil {
				t.Fatalf("got %s, expected %s", c.Phase, want)
			}
			for _, item := range a.Clips {
				if item.Automatic || item.Phase == "ready" {
					t.Fatal("unreviewed upload", item)
				}
			}
		})
	}
}

func TestStoppingAutoPostPreservesManualWork(t *testing.T) {
	a := testPostApp()
	a.setAutoPost(true, true, true, endTime.Add(-time.Minute))
	makeShare := func(id, role string) *clip {
		c := waiting(id)
		c.Automatic, c.Phase, c.Cut, c.Kills = true, "ready", &cut{0, 20000}, []replay.Kill{testPostEvent(role)}
		a.Clips = append(a.Clips, c)
		return c
	}
	manual := makeShare("manual", "Kill")
	manual.Automatic = false
	untouched := makeShare("assist", "Assist")
	unstarted := makeShare("kill", "Kill")
	inProgress := makeShare("retry", "Kill")
	inProgress.Phase, inProgress.Session, inProgress.RetryAt = "retry", "upload-session", endTime.Add(time.Hour)
	posted := makeShare("video", "Kill")
	posted.Video = "existing"
	a.setAutoPost(true, false, true, endTime.Add(time.Minute))
	if manual.Phase != "ready" || untouched.Phase != "ready" || unstarted.Phase != "choose" || unstarted.Cut != nil {
		t.Fatal("stopped the wrong jobs")
	}
	if inProgress.Phase != "failed" || inProgress.Session != "upload-session" || !inProgress.RetryAt.IsZero() || posted.Phase != "failed" || posted.Video != "existing" {
		t.Fatal("lost existing work")
	}
	a.setAutoPost(false, false, true, endTime.Add(2*time.Minute))
	if untouched.Phase != "choose" || manual.Phase != "ready" {
		t.Fatal("manual approval changed")
	}
}

func TestAutoPostStopDuringUpload(t *testing.T) {
	a := pendingUpload(t)
	c := a.Clips[0]
	c.Automatic, c.Kills[0].Role = true, "Kill"
	a.setAutoPost(true, true, false, endTime.Add(-time.Minute))
	started, done := make(chan struct{}), make(chan struct{})
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "POST /token":
			return response(200, `{"access_token":"fake"}`)
		case "PUT /upload/resume":
			close(started)
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
				t.Error("upload was not cancelled")
			}
			return response(503, "")
		}
		t.Error("unexpected request", r.Method, r.URL)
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
	w := request(a, "POST", "/auto-post", map[string]bool{"autoPost": false, "autoKills": true, "autoAssists": false})
	<-done
	if w.Code != 200 || !a.Live || a.AutoPost.enabled() || c.Phase != "failed" || c.Automatic || c.Session == "" || a.active != "" {
		t.Fatal("cancelled automatic job was not held for manual retry", c, w.Body)
	}
	a.publishNext(t.Context())
	if err := a.choose(c.ID, c.Kills[0].ID, nil, ""); err != nil || c.Automatic || c.Phase != "ready" {
		t.Fatal("manual retry was not available", err)
	}
}

func TestAutoPostThreadAlreadyTaken(t *testing.T) {
	a := testPostApp()
	c := waiting("automatic")
	a.Clips, a.PreferThread = []*clip{c}, true
	a.setAutoPost(true, true, false, endTime.Add(-time.Minute))
	a.match(endTime.Add(settle), []replay.Kill{testPostEvent("Kill")})
	lookups := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" || r.URL.Path != "/api/v10/channels/44/messages/1234" {
			t.Fatal("unexpected upload or Discord change", r.Method, r.URL)
		}
		lookups++
		return response(200, threadCard(true))
	})
	a.publishNext(t.Context())
	a.publishNext(t.Context())
	if lookups != 1 || c.Phase != "choose" || c.Automatic || c.Error != errThreadTaken.Error() || !a.PreferThread {
		t.Fatal("existing thread should send only this clip to review", c)
	}
}

func TestAutoPostWithoutBrowserOrFFmpeg(t *testing.T) {
	a := testPostApp()
	dir := t.TempDir()
	a.Settings.Folder = dir
	file := movie(t, dir, "Full replay.mp4")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	a.setAutoPost(true, true, false, endTime.Add(-time.Minute))
	a.scan(endTime.Add(time.Minute))
	c := a.Clips[0]
	cards, uploads, replies := 0, 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.Host + r.URL.Path {
		case "GET discord.com/api/v10/channels/44/messages":
			cards++
			if cards == 1 {
				return response(200, "[]")
			}
			return response(200, "["+sampleMessage+"]")
		case "GET gameinfo-ams.albiononline.com/api/gameinfo/events/475299809":
			return response(200, sampleEvent)
		case "GET discord.com/api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "POST oauth2.googleapis.com/token":
			return response(200, `{"access_token":"fake"}`)
		case "POST www.googleapis.com/upload/youtube/v3/videos":
			body, _ := io.ReadAll(r.Body)
			if !bytes.Contains(body, []byte(`"privacyStatus":"unlisted"`)) || !bytes.Contains(body, []byte(suggestedTitle(c.Kills[0]))) {
				t.Fatal("wrong video metadata")
			}
			res := response(200, "")
			res.Header.Set("Location", "https://www.googleapis.com/upload/full")
			return res
		case "PUT www.googleapis.com/upload/full":
			uploaded, _ := io.ReadAll(r.Body)
			if !bytes.Equal(uploaded, original) {
				t.Fatal("uploaded a cut instead of the full replay")
			}
			uploads++
			return response(201, `{"id":"abc123xyz00","status":{"privacyStatus":"unlisted","uploadStatus":"uploaded"}}`)
		case "POST discord.com/api/v10/channels/44/messages":
			body, _ := io.ReadAll(r.Body)
			if !bytes.Contains(body, []byte(`"message_id":"1234"`)) || !bytes.Contains(body, []byte("https://youtu.be/abc123xyz00")) {
				t.Fatal("wrong reply")
			}
			replies++
			return response(200, "{}")
		}
		t.Fatal(r.Method, r.URL)
		return nil
	})
	ctx := t.Context()
	a.poll(ctx, endTime.Add(settle))
	a.publishNext(ctx)
	if cards != 1 || c.Phase != "waiting" || uploads+replies != 0 {
		t.Fatal("posted without a card")
	}
	a.poll(ctx, endTime.Add(settle+time.Minute))
	if c.Phase != "ready" || !c.Automatic {
		t.Fatal("late kill card did not queue full replay", c, a.pollError)
	}
	a.publishNext(ctx)
	a.publishNext(ctx)
	if c.Phase != "shared" || uploads != 1 || replies != 1 {
		t.Fatal(c.Phase, c.Error, uploads, replies)
	}
}
