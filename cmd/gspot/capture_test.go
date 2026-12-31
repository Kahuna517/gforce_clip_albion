package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"gspot/internal/replay"
)

func TestCaptureOptIn(t *testing.T) {
	var stored []byte
	a := &app{saveState: func(s *state) error {
		var err error
		stored, err = json.Marshal(s)
		return err
	}}
	var readers []context.Context
	a.openPackets = func(ctx context.Context, player string) (<-chan packetEvent, error) {
		if player != "Kahuna" {
			t.Fatal("wrong character", player)
		}
		ch := make(chan packetEvent, 1)
		ch <- packetEvent{Type: "ready", Listening: true}
		readers = append(readers, ctx)
		return ch, nil
	}
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.disableCapture()
	}()
	calls := 0
	status := replayDisabled
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Header.Get("Mcp-Name") != "nvapp_overlay_get_status" {
			t.Fatal("unexpected side effect", r.URL)
		}
		calls++
		return response(200, status)
	})
	change := func(mode string, code int, want string) {
		t.Helper()
		w := request(a, "POST", "/capture", map[string]string{"captureMode": mode})
		if w.Code != code || a.CaptureMode != want || (a.stopCapture != nil) != (want != "") || a.Live {
			t.Fatalf("mode %q -> %q, HTTP %d: %s", mode, a.CaptureMode, w.Code, w.Body.String())
		}
	}
	if w := request(a, "GET", "/status", nil); !strings.Contains(w.Body.String(), `"CaptureMode":""`) || strings.Contains(w.Body.String(), `"Due"`) {
		t.Fatal(w.Body.String())
	}
	if w := request(a, "POST", "/capture", struct{}{}); w.Code != 400 {
		t.Fatal("missing capture mode accepted")
	}
	change(autoSave, 400, "")
	a.Settings.Player = "Kahuna"
	a.Settings.Folder = filepath.Join(t.TempDir(), "missing")
	change(autoSave, 400, "")
	a.Settings.Folder = t.TempDir()
	change("typo", 400, "")
	change(detectOnly, 200, detectOnly)
	if calls != 0 {
		t.Fatal("test mode or invalid setting contacted NVIDIA")
	}
	change(autoSave, 400, detectOnly)
	status = replayEnabled
	change(autoSave, 200, autoSave)
	var restored state
	if err := json.Unmarshal(stored, &restored); err != nil || restored.CaptureMode != autoSave || calls != 2 || len(restored.Clips) != 0 {
		t.Fatal("auto mode was not stored independently", err, string(stored), calls)
	}
	auto := a.saving
	change(detectOnly, 200, detectOnly)
	if len(readers) != 1 || readers[0].Err() != nil || auto.ctx.Err() == nil {
		t.Fatal("mode switch must stop saves and keep the game identity")
	}
	change("", 200, "")
	if readers[0].Err() == nil {
		t.Fatal("reader not stopped after Off", readers)
	}
	if strings.Contains(string(stored), "CaptureMode") || calls != 2 {
		t.Fatal("Off did not clear capture", string(stored))
	}
}

func gameWindow() windows.HWND { return 7 }

func TestPostKillDelaySettings(t *testing.T) {
	var stored []byte
	a := &app{state: state{CaptureMode: autoSave, Live: true}, saveState: func(s *state) (err error) {
		stored, err = json.Marshal(s)
		return err
	}}
	a.saving = &saveMode{ctx: t.Context(), since: endTime}
	a.capture = captureStatus{Linked: true, Due: endTime.Add(15 * time.Second)}
	active, capture := a.saving, a.capture
	check := func(want int) {
		t.Helper()
		w := request(a, "GET", "/status", nil)
		var got struct{ PostKillSeconds, MaxPostKillSeconds int }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.PostKillSeconds != want || got.MaxPostKillSeconds != 30 {
			t.Fatal("wrong delay on dashboard", got, err)
		}
		if a.CaptureMode != autoSave || a.saving != active || a.capture != capture || !a.Live {
			t.Fatal("changing the delay interrupted the active session")
		}
	}
	check(15)
	for _, seconds := range []any{-1, 0, 31, 1.5, "12", nil} {
		if w := request(a, "POST", "/capture-delay", map[string]any{"postKillSeconds": seconds}); w.Code != 400 || stored != nil {
			t.Fatal("accepted invalid delay", seconds, w.Code)
		}
	}
	for _, seconds := range []int{1, 30, 18} {
		if w := request(a, "POST", "/capture-delay", map[string]int{"postKillSeconds": seconds}); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		check(seconds)
		var restored state
		if err := json.Unmarshal(stored, &restored); err != nil || restored.postKillDelay() != time.Duration(seconds)*time.Second {
			t.Fatal("delay did not survive restart", err)
		}
	}
}

func TestRestoredAutoSaveChecksNVIDIA(t *testing.T) {
	a := &app{state: state{CaptureMode: autoSave, Settings: settings{Folder: t.TempDir(), Player: "Kahuna"}}}
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.disableCapture()
	}()
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Header.Get("Mcp-Name") != "nvapp_overlay_get_status" {
			t.Fatal("startup requested a save")
		}
		return response(200, replayDisabled)
	})
	if !a.restoreCapture() || a.CaptureMode != "" || a.stopCapture != nil || !strings.Contains(a.capture.Warning, "Instant Replay is off") {
		t.Fatal("no warning before the first kill when restarting with Instant Replay off")
	}
}

func TestScreenConsentDoesNotEnablePacketCapture(t *testing.T) {
	var old state
	if err := json.Unmarshal([]byte(`{"CaptureMode":"auto","Settings":{"Player":"Kahuna"}}`), &old); err != nil || old.CaptureMode != "" || old.Settings.Player != "Kahuna" {
		t.Fatal("unapproved packet capture or lost settings", old, err)
	}
}

func TestOneKillPacketStartsOnlyOneSave(t *testing.T) {
	const delay = 15 * time.Second
	s := captureSession{captureStatus: captureStatus{Listening: true}}
	s.focus(gameWindow())
	packet := func(at time.Time, victim string) {
		t.Helper()
		if err := s.receive(packetEvent{Type: "kill", At: at.UnixMilli(), Victim: victim}, at.Add(30*time.Millisecond), delay); err != nil {
			t.Fatal(err)
		}
	}
	packet(endTime, "Opponent")
	if !s.Due.Equal(endTime.Add(20*time.Second)) || !s.LastRead.Equal(endTime) || s.Victim != "Opponent" {
		t.Fatal(s)
	}
	packet(endTime.Add(time.Second), "Second")
	packet(endTime.Add(2*time.Second), "opponent")
	if !s.Due.Equal(endTime.Add(delay+time.Second)) || s.Victim != "Second" {
		t.Fatal("duplicate delayed save", s)
	}
	s.focus(0)
	s.focus(gameWindow())
	packet(endTime.Add(3*time.Second), "Opponent")
	if !s.Due.IsZero() {
		t.Fatal("duplicate survived focus change", s)
	}
	packet(endTime.Add(time.Minute), "Opponent")
	if s.Due.IsZero() {
		t.Fatal("later kill of the same opponent suppressed", s)
	}
}

func TestBackgroundAndStalePacketsNeverSave(t *testing.T) {
	const delay = 15 * time.Second
	var s captureSession
	event := packetEvent{Type: "kill", At: endTime.UnixMilli(), Victim: "Opponent"}
	if err := s.receive(event, endTime, delay); err != nil || s.Warning == "" || !s.Due.IsZero() {
		t.Fatal(err, s)
	}
	s.focus(gameWindow())
	event.Victim = "Next"
	if err := s.receive(event, endTime.Add(4*time.Second), delay); err != nil || !s.Due.IsZero() || s.Victim == "Next" {
		t.Fatal(err, s)
	}
	if err := s.receive(packetEvent{Type: "sockets"}, endTime, delay); err != nil || !s.LastRead.IsZero() || s.Watching || s.Listening {
		t.Fatal(err, s)
	}
}

func detectFight(at time.Time, delay time.Duration) captureSession {
	var s captureSession
	s.focus(gameWindow())
	s.observe(at, "Opponent", delay, nil)
	return s
}

func TestCaptureWaitsForAftermathAndReview(t *testing.T) {
	for _, live := range []bool{false, true} {
		want := "preview"
		if live {
			want = "choose"
		}
		t.Run(want, func(t *testing.T) {
			dir := t.TempDir()
			s := detectFight(endTime, 15*time.Second)
			due := endTime.Add(20 * time.Second)
			if !s.Due.Equal(due) {
				t.Fatal(s.Due)
			}
			calls := 0
			mockHTTP(t, func(r *http.Request) *http.Response {
				calls++
				switch r.Header.Get("Mcp-Name") {
				case "nvapp_overlay_get_status":
					return response(200, replayEnabled)
				case "nvapp_overlay_capture":
					return response(200, saveAccepted)
				}
				t.Fatal("unexpected external action", r.URL)
				return nil
			})
			if err := s.request(t.Context(), dir, due.Add(-time.Millisecond), gameWindow); err != nil || calls != 0 {
				t.Fatal("early save", err)
			}
			for _, at := range []time.Time{due, due.Add(time.Second)} {
				if err := s.request(t.Context(), dir, at, gameWindow); err != nil {
					t.Fatal(err)
				}
			}
			s.verify(due, nil)
			if calls != 2 || len(s.requests) != 1 || !s.Due.IsZero() || strings.Contains(s.Result, "found") {
				t.Fatal("unconfirmed or repeated save", s, calls)
			}
			fileTime := due.Add(time.Second)
			movieAt(t, dir, "auto.DVR.mp4", fileTime, 1, 60)
			a := app{state: state{Settings: settings{Folder: dir}, Live: live}}
			if changed, err := a.state.scan(endTime, fileTime.Add(6*time.Second)); err != nil || !changed {
				t.Fatal(changed, err)
			}
			if !s.verify(fileTime.Add(6*time.Second), a.Clips) || a.Clips[0].PostKillSeconds != 15 {
				t.Fatal("replay did not retain its loot time")
			}
			if len(s.requests) != 0 || s.Warning != "" || !strings.Contains(s.Result, "auto.DVR.mp4") {
				t.Fatal(s)
			}
			if !a.match(fileTime.Add(settle), []replay.Kill{{ID: 1, Time: endTime}}) || a.Clips[0].Phase != want {
				t.Fatal(a.Clips[0].Phase)
			}
			a.publishNext(t.Context())
			if calls != 2 {
				t.Fatal("published a local replay without approval")
			}
		})
	}
}

func TestLongLootDelayUsesScheduledTime(t *testing.T) {
	dir := t.TempDir()
	saves := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Header.Get("Mcp-Name") == "nvapp_overlay_get_status" {
			return response(200, replayEnabled)
		}
		saves++
		return response(200, saveAccepted)
	})
	s := detectFight(endTime, 30*time.Second)
	s.observe(endTime.Add(16*time.Second), "opponent", time.Second, nil)
	if !s.Due.Equal(endTime.Add(30 * time.Second)) {
		t.Fatal("duplicate changed a long timer", s.Due)
	}
	s.observe(endTime.Add(18*time.Second), "Second", time.Second, nil)
	due := endTime.Add(48 * time.Second)
	if !s.Due.Equal(due) {
		t.Fatal("delay was shortened mid-fight or extended indefinitely", s.Due)
	}
	if err := s.request(t.Context(), dir, due.Add(-time.Millisecond), gameWindow); err != nil || saves != 0 {
		t.Fatal("saved too early", err)
	}
	if err := s.request(t.Context(), dir, due.Add(250*time.Millisecond), gameWindow); err != nil || saves != 1 {
		t.Fatal("long delay treated as a missed replay", err)
	}
	s.observe(endTime.Add(time.Minute), "Third", time.Second, nil)
	if !s.Due.Equal(endTime.Add(80*time.Second)) || s.pending.delay != time.Second {
		t.Fatal("next fight ignored the new slider value")
	}
}

func TestRapidKillsShareOneSave(t *testing.T) {
	s := detectFight(endTime, 5*time.Second)
	for i, victim := range []string{"Next", "Third"} {
		at := endTime.Add(time.Duration(i+1) * 4 * time.Second)
		s.observe(at, victim, 5*time.Second, nil)
		s.observe(at.Add(time.Second/4), victim, 5*time.Second, nil)
		if !s.pending.first.Equal(endTime) || !s.pending.last.Equal(at) || !s.Due.Equal(at.Add(5*time.Second)) || len(s.pending.victims) != i+2 {
			t.Fatal("lost the start, last kill or delay limit", s)
		}
	}
	if s.pending.coveredBy(s.Due, 5*time.Second) || !s.pending.coveredBy(s.Due, 60*time.Second) {
		t.Fatal("must include both ends of a fight")
	}
}

func TestDoubleKillsKeepTheLootDelay(t *testing.T) {
	const delay = 12 * time.Second
	for _, ms := range []int{10930, 14464, 14717, 19999} {
		gap := time.Duration(ms) * time.Millisecond
		t.Run(gap.String(), func(t *testing.T) {
			dir := t.TempDir()
			a := testPostApp()
			a.Settings.Folder = dir
			a.setAutoPost(true, true, false, endTime.Add(-time.Hour))
			s := captureSession{replayLength: time.Minute}
			s.focus(gameWindow())
			saves := 0
			mockHTTP(t, func(r *http.Request) *http.Response {
				switch r.Header.Get("Mcp-Name") {
				case "nvapp_overlay_get_status":
					return response(200, replayEnabled)
				case "nvapp_overlay_capture":
					saves++
					return response(200, saveAccepted)
				}
				t.Fatal("unexpected action", r.URL)
				return nil
			})
			s.observe(endTime, "First", delay, nil)
			if !s.Due.Equal(endTime.Add(20 * time.Second)) {
				t.Fatal("first save leaves no time for a second kill", s.Due)
			}
			if err := s.request(t.Context(), dir, endTime.Add(min(gap, delay)), gameWindow); err != nil || saves != 0 {
				t.Fatal("saved at the old deadline", err, saves)
			}
			second := endTime.Add(gap)
			s.observe(second, "Second", delay, nil)
			due := second.Add(delay)
			if !s.Due.Equal(due) {
				t.Fatal("lost the loot delay after the second kill", s.Due)
			}
			if err := s.request(t.Context(), dir, due.Add(-time.Millisecond), gameWindow); err != nil || saves != 0 {
				t.Fatal("saved before the end of the loot delay", err, saves)
			}
			for _, at := range []time.Time{due, due.Add(time.Second)} {
				if err := s.request(t.Context(), dir, at, gameWindow); err != nil {
					t.Fatal(err)
				}
			}
			if saves != 1 || len(s.requests) != 1 {
				t.Fatal("expected one save for the fight", saves, s.requests)
			}
			movieAt(t, dir, "double.DVR.mp4", due, 1, 60)
			a.scan(due.Add(6 * time.Second))
			if !s.verify(due.Add(6*time.Second), a.Clips) || len(a.Clips) != 1 || a.Clips[0].PostKillSeconds != 12 {
				t.Fatal("missing or unverified double kill", s, a.Clips)
			}
			a.match(due.Add(settle), []replay.Kill{
				{ID: 2, Message: "222", Time: second, Role: "Kill", Killer: "Kahuna", Victim: "Second"},
				{ID: 1, Message: "111", Time: endTime, Role: "Kill", Killer: "Kahuna", Victim: "First"},
			})
			if c := a.Clips[0]; len(c.Kills) != 2 || c.Kills[0].ID != 1 || c.Phase != "ready" || !c.Automatic || c.trimmed() {
				t.Fatal("both kill cards must share one full replay", c)
			}
		})
	}
}

func TestKillAfterSoloSaveStartsANewReplay(t *testing.T) {
	const delay = 12 * time.Second
	mockHTTP(t, func(r *http.Request) *http.Response { t.Fatal("duplicate save", r.URL); return nil })
	dir := t.TempDir()
	s := detectFight(endTime, delay)
	firstSave := endTime.Add(20 * time.Second)
	// A manual save at the deadline also closes the first fight.
	movieAt(t, dir, "solo.mp4", firstSave, 1, 60)
	if err := s.request(t.Context(), dir, firstSave, gameWindow); err != nil || len(s.requests) != 1 {
		t.Fatal("first save did not finish", err, s)
	}
	next := firstSave.Add(time.Second)
	s.observe(next, "Next", delay, nil)
	if !s.pending.first.Equal(next) || len(s.pending.victims) != 1 || !s.Due.Equal(next.Add(20*time.Second)) {
		t.Fatal("next kill was folded into a completed fight", s)
	}
}

func TestReplayLengthIgnoresBackToBackSaves(t *testing.T) {
	a := testPostApp()
	first, next := waiting("full"), waiting("short")
	first.Duration = 60181 * time.Millisecond
	next.End = first.End.Add(14047 * time.Millisecond)
	next.Duration = 13917 * time.Millisecond
	a.Clips = []*clip{first, next}
	check := func(length, wait int) {
		t.Helper()
		w := request(a, "GET", "/status", nil)
		var got struct{ ReplaySeconds, DoubleKillWait int }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ReplaySeconds != length || got.DoubleKillWait != wait {
			t.Fatal("wrong replay estimate or wait on the dashboard", got, err)
		}
	}
	check(60, 20)
	// A later independent recording reflects a change in NVIDIA settings.
	short := waiting("new length")
	short.End, short.Duration = endTime.Add(time.Minute), 30*time.Second
	a.Clips = append(a.Clips, short)
	check(30, 15)
	short.Duration = 15 * time.Second
	check(15, 0)
	a.Clips = nil
	check(0, 20)
}

func TestDoubleKillTimingProtectsFirstKill(t *testing.T) {
	for _, tc := range []struct {
		length, delay, firstWait, gap, finalWait int
	}{
		{60, 12, 20, 2, 14},
		{60, 12, 20, 15, 27},
		{60, 25, 25, 23, 45},
		{30, 12, 15, 10, 15},
		{20, 12, 12, 8, 12},
	} {
		seconds := func(n int) time.Duration { return time.Duration(n) * time.Second }
		s := captureSession{replayLength: seconds(tc.length)}
		s.focus(gameWindow())
		s.observe(endTime, "First", seconds(tc.delay), nil)
		if s.Due.Sub(endTime) != seconds(tc.firstWait) {
			t.Fatal("wrong initial wait", tc, s.Due)
		}
		// New settings and estimates must not change an active fight.
		s.replayLength = 10 * time.Second
		s.observe(endTime.Add(seconds(tc.gap)), "Second", time.Second, nil)
		if s.Due.Sub(endTime) != seconds(tc.finalWait) || !s.pending.coveredBy(s.Due, seconds(tc.length)) {
			t.Fatal("lost the original timer or first kill", tc, s.Due)
		}
	}
}

func TestManualSavePreventsDuplicate(t *testing.T) {
	mockHTTP(t, func(r *http.Request) *http.Response { t.Fatal("manual save triggered NVIDIA", r.URL); return nil })
	for _, writing := range []bool{false, true} {
		dir := t.TempDir()
		s := detectFight(endTime, 15*time.Second)
		fileTime := endTime.Add(2 * time.Second)
		path := movieAt(t, dir, "manual.DVR.MP4", fileTime, 1, 60)
		if writing {
			file, err := os.OpenFile(path, os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
		}
		if err := s.request(t.Context(), dir, s.Due, gameWindow); err != nil || len(s.requests) != 1 {
			t.Fatal("did not await manual save", s, err)
		}
	}
}

func TestMissingReplayAndInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	s := detectFight(endTime, 15*time.Second)
	due := s.Due
	movieAt(t, dir, "old.mp4", endTime.Add(-time.Second), 1, 60)
	movieAt(t, dir, "short.mp4", due, 1, 1)
	movieAt(t, dir, "invalid.mp4", due, 0, 0)
	movieAt(t, dir, "future.mp4", due.Add(saveTimeout+time.Second), 1, 60)
	movieAt(t, dir, "writing.tmp", due, 1, 60)
	if found, err := recordingStarted(dir, s.pending, due); err != nil || found {
		t.Fatal("unrelated file blocked save", found, err)
	}
	var queue state
	queue.Settings.Folder = dir
	if _, err := queue.scan(endTime.Add(-time.Minute), due.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.pending.deadline = due.Add(saveTimeout)
	s.requests = []fight{s.pending}
	s.verify(due.Add(saveTimeout-1), queue.Clips)
	if len(s.requests) != 1 || s.Warning != "" {
		t.Fatal("premature confirmation or timeout", s)
	}
	s.verify(due.Add(saveTimeout), queue.Clips)
	if len(s.requests) != 0 || !strings.Contains(s.Warning, "No completed replay") || s.Result != "" {
		t.Fatal("missing timeout warning", s)
	}
}

func TestCaptureCancellation(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Header.Get("Mcp-Name") != "nvapp_overlay_get_status" {
			t.Fatal("save after cancellation")
		}
		calls++
		if calls == 2 {
			cancel()
		}
		return response(200, replayEnabled)
	})
	const delay = 15 * time.Second
	s := detectFight(endTime, 0)
	if !s.Last.Equal(endTime) || !s.Due.IsZero() || s.request(ctx, dir, endTime.Add(delay), gameWindow) != nil {
		t.Fatal("test mode queued a save", s)
	}
	s = detectFight(endTime, delay)
	s.focus(0)
	if s.Watching || !s.Due.IsZero() || s.Result != "" || s.Warning == "" || s.request(ctx, dir, endTime.Add(delay), gameWindow) != nil {
		t.Fatal("save survived switching windows", s)
	}
	s = detectFight(endTime, delay)
	if err := s.request(ctx, dir, endTime.Add(time.Minute), gameWindow); err == nil || calls != 0 {
		t.Fatal("saved after sleep", err, calls)
	}
	s = detectFight(endTime, delay)
	if err := s.request(ctx, dir, s.Due, func() windows.HWND { return 9 }); err == nil || calls != 1 {
		t.Fatal("saved after focus changed during status check", err, calls)
	}
	s = detectFight(endTime, delay)
	if err := s.request(ctx, dir, s.Due, gameWindow); !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatal("saved after Off", err, calls)
	}
}

func TestCaptureFailureIsNotRetried(t *testing.T) {
	dir := t.TempDir()
	for _, enabled := range []bool{false, true} {
		s := detectFight(endTime, 15*time.Second)
		due := s.Due
		saves := 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Header.Get("Mcp-Name") == "nvapp_overlay_get_status" {
				if enabled {
					return response(200, replayEnabled)
				}
				return response(200, replayDisabled)
			}
			saves++
			return response(503, "")
		})
		if err := s.request(t.Context(), dir, due, gameWindow); err == nil {
			t.Fatal("missing error")
		}
		if err := s.request(t.Context(), dir, due.Add(time.Second), gameWindow); err != nil || len(s.requests) != 0 || saves > 1 || (saves == 1) != enabled {
			t.Fatal("unexpected repeat", err, saves, s)
		}
	}
}
