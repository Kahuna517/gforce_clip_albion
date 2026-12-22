package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"gspot/internal/replay"
)

func TestGlobalThreadSetting(t *testing.T) {
	var saved []byte
	a := &app{saveState: func(s *state) (err error) {
		saved, err = json.Marshal(s)
		return err
	}}
	check := func(want bool) {
		t.Helper()
		var status struct{ PreferThread *bool }
		w := request(a, "GET", "/status", nil)
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.PreferThread == nil || *status.PreferThread != want {
			t.Fatalf("dashboard should prefer threads = %v", want)
		}
	}
	check(false)
	// The global switch works even with no clips and sharing off.
	if r := request(a, "POST", "/thread-mode", map[string]bool{"preferThread": true}); r.Code != 200 || a.Live {
		t.Fatal(r.Code, r.Body)
	}
	var restored state
	if err := json.Unmarshal(saved, &restored); err != nil || !restored.PreferThread {
		t.Fatal("preference did not persist immediately", err)
	}
	a.state = restored
	check(true)
	for _, bad := range []any{map[string]any{}, map[string]any{"preferThread": nil}, map[string]any{"preferThread": "yes"}} {
		if r := request(a, "POST", "/thread-mode", bad); r.Code != 400 {
			t.Fatal("invalid setting accepted", bad)
		}
		check(true)
	}
	if r := request(a, "POST", "/thread-mode", map[string]bool{"preferThread": false}); r.Code != 200 {
		t.Fatal(r.Code, r.Body)
	}
	check(false)
	var disabled state
	if err := json.Unmarshal(saved, &disabled); err != nil || disabled.PreferThread {
		t.Fatal("did not persist normal replies", err)
	}
}

func TestAllSharesUseGlobalSettingAndRetriesKeepTheirDestination(t *testing.T) {
	a := pendingUpload(t)
	first := a.Clips[0]
	first.Phase, first.Session = "choose", ""
	second := &clip{recording: recording{ID: "second", Duration: time.Minute, Phase: "choose", Kills: []replay.Kill{{ID: 2}}}}
	third := &clip{recording: recording{ID: "third", Duration: time.Minute, Phase: "choose", Kills: []replay.Kill{{ID: 3}}}}
	a.Clips = append(a.Clips, second, third)
	set := func(on bool) {
		t.Helper()
		if r := request(a, "POST", "/thread-mode", map[string]bool{"preferThread": on}); r.Code != 200 {
			t.Fatal(r.Code, r.Body)
		}
	}
	share := func(c *clip, wantThread bool) {
		t.Helper()
		w := request(a, "POST", "/choose", map[string]any{"id": c.ID, "event": c.Kills[0].ID, "title": "Replay", "cut": cut{0, 1000}})
		if w.Code != 200 || c.Phase != "ready" || c.PostAsThread != wantThread || a.PreferThread != wantThread {
			t.Fatal("unexpected share destination", c.Phase, c.PostAsThread, w.Body)
		}
	}
	set(true)
	share(first, true)
	share(second, true)
	first.Phase, first.Video = "failed", "abc123xyz00"
	set(false)
	share(third, false)
	if !first.PostAsThread || !second.PostAsThread || second.Phase != "ready" {
		t.Fatal("setting changed an earlier approval")
	}
	w := request(a, "POST", "/choose", map[string]any{"id": first.ID, "event": first.Kills[0].ID})
	if w.Code != 200 || !first.PostAsThread || first.Phase != "ready" || a.PreferThread {
		t.Fatal("retry changed the approved destination or global setting")
	}
}

const (
	threadBot    = `{"id":"99","bot":true}`
	threadJSON   = `{"id":"1234","guild_id":"11","parent_id":"44","type":11,"owner_id":"99","name":"🎬 Watch replay","thread_metadata":{"archived":false,"locked":false}}`
	threadVideo  = `{"id":"2222","channel_id":"1234","type":0,"author":{"id":"99","bot":true},"content":"https://youtu.be/abc123xyz00"}`
	threadNotice = `{"id":"3333","channel_id":"44","type":18,"timestamp":"2026-12-20T17:15:00Z","author":{"id":"99","bot":true},"content":"🎬 Watch replay","message_reference":{"channel_id":"1234","guild_id":"11"}}`
)

func threadCard(exists bool) string {
	flags := 0
	if exists {
		flags = 32
	}
	return fmt.Sprintf(`{"channel_id":"44","flags":%d,%s`, flags, sampleMessage[1:])
}

func TestPublishReplayThread(t *testing.T) {
	for _, tc := range []string{"normal", "automatic assist", "no notice", "lost creation response", "lost post response", "lost archive response", "lost cleanup response"} {
		t.Run(tc, func(t *testing.T) {
			var a *app
			if tc == "automatic assist" {
				a = testPostApp()
				a.Settings.Folder, a.Settings.Player = t.TempDir(), "DaunVAtake"
				a.Language, a.PreferThread = "ru", true
				a.setAutoPost(true, false, true, endTime.Add(-time.Minute))
				movie(t, a.Settings.Folder, "Manual assist.DVR.mp4")
				a.scan(endTime.Add(time.Minute))
			} else {
				a = pendingUpload(t)
				a.Clips[0].PostAsThread = true
			}
			c := a.Clips[0]
			uploads, creates, posts, archives, deletes := 0, 0, 0, 0, 0
			archived := strings.Replace(threadJSON, `"archived":false`, `"archived":true`, 1)
			mockHTTP(t, func(r *http.Request) *http.Response {
				switch r.Method + " " + r.Host + r.URL.Path {
				case "GET gameinfo-ams.albiononline.com/api/gameinfo/events/475299809":
					return response(200, sampleEvent)
				case "POST oauth2.googleapis.com/token":
					return response(200, `{"access_token":"test-access"}`)
				case "POST www.googleapis.com/upload/youtube/v3/videos":
					if tc != "automatic assist" {
						t.Fatal("started a second upload")
					}
					res := response(200, "")
					res.Header.Set("Location", "https://www.googleapis.com/upload/resume")
					return res
				case "PUT www.googleapis.com/upload/resume":
					uploads++
					return response(201, `{"id":"abc123xyz00","status":{"privacyStatus":"unlisted","uploadStatus":"uploaded"}}`)
				case "GET discord.com/api/v10/channels/44/messages/1234":
					return response(200, threadCard(creates > 0))
				case "GET discord.com/api/v10/users/@me":
					return response(200, threadBot)
				case "POST discord.com/api/v10/channels/44/messages/1234/threads":
					var start struct {
						Name     string
						Duration int `json:"auto_archive_duration"`
					}
					if json.NewDecoder(r.Body).Decode(&start) != nil || start.Name != "🎬 Watch replay" || start.Duration != 60 || c.Video != "abc123xyz00" {
						t.Fatal("wrong thread or missing upload")
					}
					creates++
					if tc == "lost creation response" {
						return response(502, "")
					}
					return response(201, threadJSON)
				case "GET discord.com/api/v10/channels/1234":
					if archives > 0 {
						return response(200, archived)
					}
					return response(200, threadJSON)
				case "GET discord.com/api/v10/channels/1234/messages":
					if posts > 0 {
						return response(200, `[`+threadVideo+`,{"type":21}]`)
					}
					return response(200, `[{"type":21}]`)
				case "POST discord.com/api/v10/channels/1234/messages":
					body, _ := io.ReadAll(r.Body)
					for _, required := range []string{`"content":"https://youtu.be/abc123xyz00"`, `"parse":[]`, `"flags":4096`, `"nonce":"clip-1234"`, `"enforce_nonce":true`} {
						if !strings.Contains(string(body), required) {
							t.Fatalf("missing %s from %s", required, body)
						}
					}
					posts++
					if tc == "lost post response" {
						return response(502, "")
					}
					return response(200, threadVideo)
				case "PATCH discord.com/api/v10/channels/1234":
					body, _ := io.ReadAll(r.Body)
					if string(body) != `{"archived":true}` || posts != 1 {
						t.Fatal("unexpected archive", string(body))
					}
					archives++
					if tc == "lost archive response" {
						return response(502, "")
					}
					return response(200, archived)
				case "GET discord.com/api/v10/channels/44/messages":
					if tc == "automatic assist" && c.Phase == "waiting" {
						return response(200, "["+sampleMessage+"]")
					}
					if archives != 1 {
						t.Fatal("cleanup before archiving")
					}
					// Wrong owner, wrong thread, ordinary reply and original card are never cleanup targets.
					other := strings.ReplaceAll(threadNotice, "3333", "4444")
					messages := []string{strings.Replace(other, `"99"`, `"88"`, 1), strings.Replace(other, `"1234"`, `"5678"`, 1), strings.Replace(other, `"type":18`, `"type":19`, 1)}
					if tc != "no notice" && deletes == 0 {
						messages = append(messages, threadNotice)
					}
					messages = append(messages, threadCard(true))
					return response(200, "["+strings.Join(messages, ",")+"]")
				case "DELETE discord.com/api/v10/channels/44/messages/3333":
					deletes++
					if tc == "lost cleanup response" {
						return response(502, "")
					}
					return response(204, "")
				}
				t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				return nil
			})
			if tc == "automatic assist" {
				a.poll(t.Context(), endTime.Add(settle))
				if c.Phase != "ready" || !c.Automatic || !c.PostAsThread || c.trimmed() || c.Kills[0].Role != "Assist" {
					t.Fatal("assist was not queued for full thread sharing", c)
				}
			}
			a.publishNext(t.Context())
			if strings.HasPrefix(tc, "lost") {
				if c.Phase != "retry" || c.Video == "" {
					t.Fatal("lost the upload", c.Phase, c.Error)
				}
				c.RetryAt = time.Time{}
				a.publishNext(t.Context())
			}
			wantDeletes := 1
			if tc == "no notice" {
				wantDeletes = 0
			}
			if c.Phase != "shared" || uploads != 1 || creates != 1 || posts != 1 || archives != 1 || deletes != wantDeletes {
				t.Fatal(c.Phase, c.Error, uploads, creates, posts, archives, deletes)
			}
		})
	}
}

func TestOccupiedCardReturnsToReviewBeforeUpload(t *testing.T) {
	a := pendingUpload(t)
	c := a.Clips[0]
	c.Session, c.PostAsThread = "", true
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" || r.URL.Path != "/api/v10/channels/44/messages/1234" {
			t.Fatal(r.Method, r.URL)
		}
		return response(200, threadCard(true))
	})
	a.publishNext(t.Context())
	if c.Phase != "choose" || c.Error != errThreadTaken.Error() || c.Video != "" {
		t.Fatal(c.Phase, c.Error)
	}
}

func TestThreadRetryLeavesOtherConversationsAlone(t *testing.T) {
	for _, tc := range []struct{ name, thread, messages string }{
		{"different owner", strings.Replace(threadJSON, `"99"`, `"98"`, 1), ""},
		{"different parent", strings.Replace(threadJSON, `"44"`, `"45"`, 1), ""},
		{"renamed", strings.Replace(threadJSON, "Watch replay", "Guild chat", 1), ""},
		{"locked", strings.Replace(threadJSON, `"locked":false`, `"locked":true`, 1), ""},
		{"archived without video", strings.Replace(threadJSON, `"archived":false`, `"archived":true`, 1), "[]"},
		{"another video", threadJSON, "[" + strings.Replace(threadVideo, "abc123xyz00", "other", 1) + "]"},
		{"discussion", threadJSON, `[` + threadVideo + `,{"type":0,"content":"hi"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := pendingUpload(t)
			c := a.Clips[0]
			c.Session, c.Video, c.PostAsThread = "", "abc123xyz00", true
			mockHTTP(t, func(r *http.Request) *http.Response {
				if r.Method != "GET" {
					t.Fatal("changed another thread or sent a fallback reply", r.Method, r.URL)
				}
				switch r.URL.Path {
				case "/api/v10/channels/44/messages/1234":
					return response(200, threadCard(true))
				case "/api/v10/users/@me":
					return response(200, threadBot)
				case "/api/v10/channels/1234":
					return response(200, tc.thread)
				case "/api/v10/channels/1234/messages":
					if tc.messages != "" {
						return response(200, tc.messages)
					}
				}
				t.Fatal("unexpected request", r.URL)
				return nil
			})
			a.publishNext(t.Context())
			if c.Phase != "failed" || c.Video == "" || !c.PostAsThread {
				t.Fatal(c.Phase, c.Error)
			}
		})
	}
}
