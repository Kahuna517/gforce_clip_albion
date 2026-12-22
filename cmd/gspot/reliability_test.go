package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gspot/internal/replay"
)

func TestKillBoardChecksEachClipAfterFiveMinutesThenEveryMinute(t *testing.T) {
	first, second := waiting("first"), waiting("second")
	second.End = first.End.Add(30 * time.Second)
	a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55", Player: "Kahuna"}, Clips: []*clip{first, second}},
		cache: make(map[int64]replay.Event), saveState: func(*state) error { return nil }}
	checks := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" {
			t.Fatal("lookup tried to publish a video")
		}
		if r.Host == "discord.com" {
			checks++
			if checks < 3 {
				return response(200, "[]")
			}
			return response(200, "["+sampleMessage+"]")
		}
		return response(200, sampleEvent)
	})
	check := func(at time.Time, want int) {
		t.Helper()
		a.poll(t.Context(), at)
		if checks != want {
			t.Fatalf("at %v after first replay, got %d checks, want %d", at.Sub(first.End), checks, want)
		}
	}
	due := first.End.Add(5 * time.Minute)
	check(due.Add(-time.Millisecond), 0)
	check(due, 1)
	check(due.Add(30*time.Second), 2)
	check(due.Add(time.Minute-time.Millisecond), 2)
	check(due.Add(time.Minute), 3)
	if first.Phase != "choose" || second.Phase != "waiting" {
		t.Fatal("expected only the first clip ready for review", first.Phase, second.Phase)
	}
	check(due.Add(90*time.Second), 4)
	check(due.Add(2*time.Minute), 4)
	check(second.End.Add(time.Hour), 4)
	if second.Phase != "missed" {
		t.Fatal("unmatched clip did not expire")
	}
}

func TestKillBoardRateLimitAppliesToNewlyDueClips(t *testing.T) {
	first, second := waiting("first"), waiting("second")
	second.End = first.End.Add(30 * time.Second)
	a := app{state: state{Clips: []*clip{first, second}}}
	checks := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		checks++
		if checks == 1 {
			res := response(http.StatusTooManyRequests, "")
			res.Header.Set("Retry-After", "90")
			return res
		}
		return response(200, "[]")
	})
	due := first.End.Add(settle)
	a.poll(t.Context(), due)
	a.poll(t.Context(), due.Add(30*time.Second))
	a.poll(t.Context(), due.Add(time.Minute))
	if checks != 1 || a.pollError == "" {
		t.Fatal("ignored channel rate limit", checks, a.pollError)
	}
	a.poll(t.Context(), due.Add(91*time.Second))
	if checks != 2 || a.pollError != "" {
		t.Fatal("expected a single check for both clips after the rate limit", checks, a.pollError)
	}
}

func TestQmileReplayWithLateCard(t *testing.T) {
	// Measured from the July 15 AV1 copy. Only the Discord message and its delay are simulated.
	end := time.Date(2026, 7, 15, 18, 57, 51, 764182600, time.UTC)
	dir := t.TempDir()
	movieAt(t, dir, "qmile.DVR.mp4", end, 48_000, 8_884_400)
	a := app{state: state{Settings: settings{Folder: dir, Channel: "44", Author: "55", Player: "Kahuna"}},
		cache: make(map[int64]replay.Event), saveState: func(*state) error { return nil }}
	a.scan(end.Add(time.Minute))
	if len(a.Clips) != 1 || a.Clips[0].Duration.Round(time.Millisecond) != 185_092*time.Millisecond {
		t.Fatal("wrong replay duration", a.Clips, a.scanError)
	}
	c := a.Clips[0]
	const event = `{"EventId":401453461,"TimeStamp":"2026-07-15T18:57:31.800870Z","Type":"KILL","Killer":{"Name":"Kahuna"},"Victim":{"Name":"Qmile"},"Participants":[{"Name":"Kahuna"}]}`
	const card = `{"id":"7654","timestamp":"2026-07-15T19:09:00Z","author":{"id":"55","bot":true},"embeds":[{"url":"https://killboard-1.com/eu/event/401453461"}]}`
	posted := false
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" {
			t.Fatal("preview attempted to publish")
		}
		switch r.URL.Path {
		case "/api/v10/channels/44/messages":
			if !posted {
				return response(200, "[]")
			}
			return response(200, "["+card+","+card+"]")
		case "/api/gameinfo/events/401453461":
			return response(200, event)
		default:
			t.Fatal(r.URL)
			return nil
		}
	})
	a.poll(t.Context(), end.Add(settle))
	if c.Phase != "waiting" {
		t.Fatal(c.Phase)
	}
	posted = true
	a.poll(t.Context(), end.Add(12*time.Minute))
	a.publishNext(t.Context())
	if c.Phase != "preview" || len(c.Kills) != 1 {
		t.Fatal(c, a.pollError)
	}
	k := c.Kills[0]
	if k.Role != "Kill" || k.Victim != "Qmile" || k.Message != "7654" || c.End.Sub(k.Time) != 19_963_312_600*time.Nanosecond {
		t.Fatalf("wrong event or time: %+v", k)
	}
}

func pendingUpload(t *testing.T) *app {
	t.Helper()
	dir := t.TempDir()
	movie(t, dir, "first.mp4")
	a := &app{state: state{Live: true, Settings: settings{Folder: dir, Channel: "44", Author: "55"}},
		saveState: func(*state) error { return nil }}
	a.scan(endTime.Add(time.Minute))
	c := a.Clips[0]
	c.Phase, c.Session = "ready", "https://www.googleapis.com/upload/resume"
	c.Cut = &cut{0, c.Duration.Milliseconds()}
	c.Kills = []replay.Kill{{ID: 475299809, Message: "1234", Time: endTime.Add(-8 * time.Second)}}
	return a
}

func TestInterruptedUploadAndLostReplyConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := pendingUpload(t)
		var saved []byte
		a.saveState = func(s *state) (err error) {
			saved, err = json.Marshal(s)
			return err
		}
		c := a.Clips[0]
		puts, replies := 0, 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v10/channels/44/messages/1234":
				return response(200, sampleMessage)
			case "POST /token":
				return response(200, `{"access_token":"test-access"}`)
			case "PUT /upload/resume":
				puts++
				rangeHeader := r.Header.Get("Content-Range")
				switch puts {
				case 1, 3:
					if rangeHeader != "bytes */36" {
						t.Fatal("resumed without a status probe", rangeHeader)
					}
					res := response(308, "")
					if puts == 3 {
						res.Header.Set("Range", "bytes=0-12")
					}
					return res
				case 2:
					if rangeHeader != "bytes 0-35/36" {
						t.Fatal(rangeHeader)
					}
					res := response(503, "")
					res.Header.Set("Retry-After", "50")
					return res
				case 4:
					if rangeHeader != "bytes 13-35/36" {
						t.Fatal("did not resume at the first missing byte", rangeHeader)
					}
					return response(201, `{"id":"saved-video","status":{"privacyStatus":"unlisted","uploadStatus":"uploaded"}}`)
				}
			case "POST /api/v10/channels/44/messages":
				replies++
				// Discord created the reply before the connection failed.
				return response(502, "")
			case "GET /api/v10/channels/44/messages":
				return response(200, `[{"timestamp":"2026-12-20T17:21:00Z","author":{"id":"99","bot":true},"content":"https://youtu.be/saved-video","message_reference":{"message_id":"1234"}}]`)
			}
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil
		})
		a.publishNext(t.Context())
		if c.Phase != "retry" || puts != 2 || replies != 0 {
			t.Fatal("interrupted upload", c.Phase, c.Error, puts, replies)
		}
		var restored state
		if err := json.Unmarshal(saved, &restored); err != nil {
			t.Fatal(err)
		}
		a.state = restored
		c = a.Clips[0]
		time.Sleep(49 * time.Second)
		a.publishNext(t.Context())
		if puts != 2 {
			t.Fatal("ignored Retry-After on restart")
		}
		time.Sleep(time.Second)
		a.publishNext(t.Context())
		if c.Phase != "retry" || c.Video != "saved-video" || replies != 1 {
			t.Fatal("lost reply", c.Phase, c.Error, c.Video, replies)
		}
		time.Sleep(time.Minute)
		a.publishNext(t.Context())
		if c.Phase != "shared" || c.Error != "" || puts != 4 || replies != 1 {
			t.Fatal("duplicated upload or reply", c.Phase, c.Error, puts, replies)
		}
	})
}

func TestOutageCannotAutoShareExpiredClip(t *testing.T) {
	c := waiting("old")
	a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55", Player: "Kahuna"}, Clips: []*clip{c}},
		cache: make(map[int64]replay.Event), saveState: func(*state) error { return nil }}
	down := true
	mockHTTP(t, func(r *http.Request) *http.Response {
		if down {
			return response(503, "")
		}
		if r.Host == "discord.com" {
			return response(200, "["+sampleMessage+"]")
		}
		return response(200, sampleEvent)
	})
	a.poll(t.Context(), endTime.Add(settle))
	if c.Phase != "waiting" || a.pollError == "" {
		t.Fatal(c.Phase, a.pollError)
	}
	down = false
	a.poll(t.Context(), endTime.Add(2*expire))
	if c.Phase != "missed" || len(c.Kills) != 0 || a.pollError != "" {
		t.Fatalf("old clip after outage: %+v, %q", c, a.pollError)
	}
}

func TestResultCrossingDeadlineBetweenWatcherTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := waiting("deadline")
		a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55", Player: "Kahuna"}, Clips: []*clip{c}},
			cache: make(map[int64]replay.Event), saveState: func(*state) error { return nil }}
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Host == "discord.com" {
				time.Sleep(2 * time.Second)
				return response(200, "["+sampleMessage+"]")
			}
			return response(200, sampleEvent)
		})
		a.poll(t.Context(), endTime.Add(expire-time.Second))
		if c.Phase != "missed" || len(c.Kills) != 0 {
			t.Fatal("late response matched before next scan", c.Phase)
		}
	})
}

func TestEditedCardWithAnotherEventCannotReceiveReply(t *testing.T) {
	k := replay.Kill{ID: 475299809, Message: "1234", Time: endTime.Add(-8 * time.Second)}
	c := &clip{recording: recording{ID: "uploaded", Phase: "ready", Kills: []replay.Kill{k}, Video: "saved-video"}}
	a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55"}, Clips: []*clip{c}},
		saveState: func(*state) error { return nil }}
	changed := strings.Replace(sampleMessage, `"https://killboard-1.com"`, `"https://killboard-1.com/eu/event/42"`, 1)
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" {
			t.Fatal("replied to a card with two different events")
		}
		if strings.HasSuffix(r.URL.Path, "/1234") {
			return response(200, changed)
		}
		return response(200, "[]")
	})
	a.publishNext(t.Context())
	if c.Phase != "failed" || c.Video != "saved-video" {
		t.Fatal(c.Phase, c.Error)
	}
}

func TestWatcherContinuesDuringUpload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(endTime.Add(time.Minute).Sub(time.Now()))
		a := pendingUpload(t)
		uploads := 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			switch r.Host {
			case "discord.com":
				return response(200, sampleMessage)
			case "oauth2.googleapis.com":
				return response(200, `{"access_token":"test-access"}`)
			case "www.googleapis.com":
				uploads++
				<-r.Context().Done()
				return response(503, "")
			default:
				t.Error("unexpected request", r.URL)
				return response(400, "")
			}
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go a.run(ctx)
		time.Sleep(6 * time.Second)
		synctest.Wait()
		movie(t, a.Settings.Folder, "second.mp4")
		time.Sleep(12 * time.Second)
		synctest.Wait()
		if len(a.Clips) != 2 || uploads != 1 {
			t.Fatalf("while upload blocked: %d clips, %d uploads", len(a.Clips), uploads)
		}
	})
}

func TestExpiredUploadRequiresManualRestart(t *testing.T) {
	a := pendingUpload(t)
	c := a.Clips[0]
	probes := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "POST /token":
			return response(200, `{"access_token":"test-access"}`)
		case "PUT /upload/resume":
			probes++
			return response(404, "")
		}
		t.Fatal("started another upload without confirmation", r.URL)
		return nil
	})
	a.publishNext(t.Context())
	a.publishNext(t.Context())
	if c.Phase != "failed" || c.Session != "" || !strings.Contains(c.Error, "YouTube Studio") || probes != 1 {
		t.Fatal("unusable upload session", c.Phase, c.Error, probes)
	}
	if err := a.choose(c.ID, c.Kills[0].ID, nil, ""); err != nil || c.Phase != "ready" || c.Session != "" {
		t.Fatal("manual restart", c.Phase, err)
	}
}

func TestRetryLimitAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := pendingUpload(t)
		c := a.Clips[0]
		calls := 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			calls++
			return response(503, "")
		})
		for i, delay := range []time.Duration{15 * time.Second, 30 * time.Second, time.Minute} {
			a.publishNext(t.Context())
			if c.Phase != "retry" || time.Until(c.RetryAt) != delay || !a.claimed(c.Kills[0].ID) {
				t.Fatal("scheduled retry lost its event or delay", i, c)
			}
			time.Sleep(delay)
		}
		a.publishNext(t.Context())
		time.Sleep(time.Hour)
		a.publishNext(t.Context())
		if c.Phase != "failed" || calls != 4 {
			t.Fatal("retry limit", c.Phase, calls)
		}
		if err := a.choose(c.ID, c.Kills[0].ID, nil, ""); err != nil {
			t.Fatal(err)
		}
		a.publishNext(t.Context())
		if err := a.choose(c.ID, 0, nil, ""); err != nil || c.Phase != "skipped" || !c.RetryAt.IsZero() {
			t.Fatal("skip scheduled retry", c, err)
		}
		time.Sleep(time.Minute)
		a.publishNext(t.Context())
		if calls != 5 {
			t.Fatal("retry ran after skip", calls)
		}
	})
}

func TestStopSharingCancelsYouTubeDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := pendingUpload(t)
		mockHTTP(t, func(r *http.Request) *http.Response {
			switch r.Host {
			case "discord.com":
				return response(200, sampleMessage)
			case "oauth2.googleapis.com":
				return response(200, `{"access_token":"test-access"}`)
			}
			if r.Header.Get("Content-Range") != "bytes */36" {
				t.Error("sent video after stop")
				return response(400, "")
			}
			res := response(308, "")
			res.Header.Set("Retry-After", time.Now().UTC().Add(time.Hour).Format(http.TimeFormat))
			return res
		})
		go a.publishNext(t.Context())
		synctest.Wait()
		if a.active == "" {
			t.Fatal("no pending upload")
		}
		if w := request(a, "POST", "/mode", map[string]bool{"Live": false}); w.Code != 200 {
			t.Fatal(w.Body)
		}
		synctest.Wait()
		if a.active != "" || a.Clips[0].Phase != "skipped" {
			t.Fatal("still waiting after stop")
		}
	})
}

func TestDisconnectedUploadHidesSession(t *testing.T) {
	req, err := http.NewRequest("PUT", "https://www.googleapis.com/upload?upload_id=private", nil)
	if err != nil {
		t.Fatal(err)
	}
	err = connectionError(req, &url.Error{Op: "Put", URL: req.URL.String(), Err: io.ErrUnexpectedEOF})
	if _, ok := err.(*temporaryError); !ok || strings.Contains(err.Error(), "private") {
		t.Fatal("connection error leaked the session or was permanent")
	}
}

func TestSlowHistoryDoesNotBlockWatchingOrExpireLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := endTime.Add(expire - 15*time.Second)
		time.Sleep(now.Sub(time.Now()))
		dir := t.TempDir()
		c := waiting("almost-expired")
		a := app{state: state{Live: true, Settings: settings{Folder: dir, Channel: "44", Author: "55", Player: "Kahuna"}, Clips: []*clip{c}},
			cache: make(map[int64]replay.Event), saveState: func(*state) error { return nil }}
		history := make(chan struct{})
		calls := 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Host == "gameinfo-ams.albiononline.com" {
				return response(200, sampleEvent)
			}
			if r.Method != "GET" || r.URL.Path != "/api/v10/channels/44/messages" {
				t.Error("attempted to publish an expired clip")
				return response(400, "")
			}
			calls++
			select {
			case <-history:
				return response(200, "["+sampleMessage+"]")
			case <-r.Context().Done():
				return response(503, "")
			}
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go a.run(ctx)
		time.Sleep(6 * time.Second)
		synctest.Wait()
		movieAt(t, dir, "new.mp4", time.Now(), 1000, 20000)
		time.Sleep(12 * time.Second)
		synctest.Wait()
		if len(a.Clips) != 2 || calls != 1 || c.Phase != "missed" {
			t.Errorf("while history pending: %d clips, %d calls, old phase %s", len(a.Clips), calls, c.Phase)
		}
		close(history)
		synctest.Wait()
		if c.Phase != "missed" || len(c.Kills) != 0 {
			t.Fatal("late result revived a clip", c.Phase)
		}
	})
}

func TestPartialResponsesCannotMakeOneKillLookUnique(t *testing.T) {
	for _, missing := range []string{"timestamp", "type"} {
		t.Run(missing, func(t *testing.T) {
			a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55", Player: "Kahuna"}, Clips: []*clip{waiting("new")}},
				cache: make(map[int64]replay.Event), saveState: func(*state) error { return nil }}
			other := strings.ReplaceAll(strings.Replace(sampleMessage, `"id":"1234"`, `"id":"2345"`, 1), "475299809", "42")
			otherEvent := strings.Replace(sampleEvent, "475299809", "42", 1)
			if missing == "timestamp" {
				other = strings.Replace(other, `"timestamp"`, `"missing"`, 1)
			} else {
				otherEvent = strings.Replace(otherEvent, `"Type"`, `"missing"`, 1)
			}
			mockHTTP(t, func(r *http.Request) *http.Response {
				if r.Host == "discord.com" {
					return response(200, "["+sampleMessage+","+other+"]")
				}
				if strings.HasSuffix(r.URL.Path, "/42") {
					return response(200, otherEvent)
				}
				return response(200, sampleEvent)
			})
			a.poll(t.Context(), endTime.Add(settle))
			if a.Clips[0].Phase != "waiting" || a.pollError == "" {
				t.Fatal("partial result selected a clip", a.Clips[0].Phase, a.pollError)
			}
		})
	}
}
