package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Discord immediately returns the source and proxy URLs. The video type and
// dimensions can arrive on a later update to this same message.
func cloudGalleryPost(video string, thread, ready bool) string {
	fields := `"channel_id":"44","type":19,"message_reference":{"message_id":"1234"},"flags":32768`
	if thread {
		fields = `"channel_id":"1234","type":0,"flags":36864`
	}
	info := ""
	if ready {
		info = `,"content_type":"video/mp4","width":1920,"height":1080`
	}
	return fmt.Sprintf(`{"id":"2222",%s,"timestamp":"2026-12-20T17:21:00Z","author":{"id":"99","bot":true},
 "components":[{"type":12,"items":[{"description":"Albion Online replay","media":{"url":%q,"proxy_url":"https://example.invalid/video"%s}}]}]}`, fields, video, info)
}

func TestWaitForVideoBeforeArchivingThread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := pendingUpload(t)
		c := a.Clips[0]
		c.Video, c.Session, c.PostAsThread = cloudLink("replay_thread"), "", true
		c.Kills[0] = testPostEvent("Kill")
		creates, posts, checks, closes := 0, 0, 0, 0
		edits, sourceChecks := 0, 0
		postedAt := time.Now()
		player := func(ready bool) string {
			body := strings.Replace(cloudGalleryPost(c.Video, true, ready), "2026-12-20T17:21:00Z", postedAt.Format(time.RFC3339), 1)
			if edits > 0 {
				body = strings.Replace(body, replayDescription, "Kahuna vs Enemy · Replay", 1)
			}
			return body
		}
		ready := false
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Host == "res.cloudinary.com" {
				sourceChecks++
				return cloudVideoHeader(t, r, c.Video)
			}
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v10/channels/44/messages/1234":
				return response(200, threadCard(creates > 0))
			case "GET /api/v10/users/@me":
				return response(200, threadBot)
			case "POST /api/v10/channels/44/messages/1234/threads":
				if sourceChecks != 1 {
					t.Error("thread created before checking the public video")
				}
				creates++
				return response(201, threadJSON)
			case "GET /api/v10/channels/1234":
				return response(200, threadJSON)
			case "POST /api/v10/channels/1234/messages":
				posts++
				checkCloudinaryGallery(t, r, c.Video, true)
				return response(200, player(false))
			case "GET /api/v10/channels/1234/messages":
				return response(200, "["+player(false)+"]")
			case "GET /api/v10/channels/1234/messages/2222":
				checks++
				ready = edits == 1
				return response(200, player(ready))
			case "PATCH /api/v10/channels/1234/messages/2222":
				if time.Since(postedAt) < 6*time.Minute || sourceChecks != 2 {
					t.Error("refreshed too early or without checking the source")
				}
				var fields map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 2 || string(fields["allowed_mentions"]) != `{"parse":[]}` ||
					string(fields["components"]) != fmt.Sprintf(`[{"type":12,"items":[{"media":{"url":%q},"description":"Kahuna vs Enemy · Replay"}]}]`, c.Video) {
					t.Error("edit did not preserve the source or disabled mentions")
				}
				edits++
				return response(200, player(false))
			case "PATCH /api/v10/channels/1234":
				if !ready {
					t.Error("archived a 0x0 video before Discord recognized it")
				}
				closes++
				return response(200, strings.Replace(threadJSON, `"archived":false`, `"archived":true`, 1))
			case "GET /api/v10/channels/44/messages":
				return response(200, "[]")
			}
			t.Fatal("unexpected request", r.Method, r.URL)
			return nil
		})
		a.publishNext(t.Context())
		if c.Phase != "retry" || closes != 0 || checks == 0 || posts != 1 || c.Video == "" || c.PlayerMessage != "2222" || !c.RetryAt.Equal(postedAt.Add(6*time.Minute)) {
			t.Fatal("incomplete player must stay pending", c.Phase, checks, posts, c.Error)
		}
		saved, err := json.Marshal(a.state)
		if err != nil {
			t.Fatal(err)
		}
		a = testPostApp()
		if err := json.Unmarshal(saved, &a.state); err != nil {
			t.Fatal(err)
		}
		c = a.Clips[0]
		a.publishNext(t.Context())
		if c.PlayerMessage != "2222" || edits != 0 {
			t.Fatal("did not preserve the scheduled message on restart")
		}
		time.Sleep(time.Until(c.RetryAt))
		oldChecks := checks
		a.publishNext(t.Context())
		if c.Phase != "shared" || creates != 1 || posts != 1 || edits != 1 || closes != 1 || checks <= oldChecks || c.PlayerMessage != "" {
			t.Fatal("must repair the original post and then close once", c.Phase, creates, posts, edits, checks, closes, c.Error)
		}
	})
}

func TestPendingPlayerOnlyChangesTheOriginalBotPost(t *testing.T) {
	for _, tc := range []string{"ready", "removed", "changed source", "different bot", "edited", "changed card", "lost edit response", "missing thread", "missing thread message", "other discussion"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := pendingUpload(t)
				c := a.Clips[0]
				c.Kills[0] = testPostEvent("Kill")
				c.Video, c.Session, c.PlayerMessage = cloudLink("replay_pending"), "", "2222"
				c.PostAsThread = strings.Contains(tc, "thread") || tc == "other discussion"
				edits := 0
				mockHTTP(t, func(r *http.Request) *http.Response {
					switch r.Method + " " + r.URL.Path {
					case "GET /api/v10/channels/44/messages/1234":
						return response(200, threadCard(c.PostAsThread && tc != "missing thread"))
					case "GET /api/v10/users/@me":
						return response(200, threadBot)
					case "GET /api/v10/channels/1234":
						return response(200, threadJSON)
					case "GET /api/v10/channels/1234/messages":
						if tc == "other discussion" {
							return response(200, "["+cloudGalleryPost(c.Video, true, false)+`,{"content":"hi"}]`)
						}
						return response(200, "[]")
					case "GET /api/v10/channels/44/messages/2222":
						m := cloudGalleryPost(c.Video, false, tc == "ready" || edits > 0)
						switch tc {
						case "removed":
							return response(404, "")
						case "changed source":
							m = strings.Replace(m, c.Video, cloudLink("replay_wrong"), 1)
						case "different bot":
							m = strings.Replace(m, `"id":"99"`, `"id":"98"`, 1)
						case "changed card":
							m = strings.Replace(m, `"message_id":"1234"`, `"message_id":"1235"`, 1)
						case "edited":
							m = `{"edited_timestamp":"2026-12-20T17:21:15Z",` + m[1:]
						case "lost edit response":
							if edits > 0 {
								m = strings.Replace(m, replayDescription, "Kahuna vs Enemy · Replay", 1)
							}
						}
						return response(200, m)
					}
					if tc == "lost edit response" {
						if r.Host == "res.cloudinary.com" {
							return cloudVideoHeader(t, r, c.Video)
						}
						if r.Method == "PATCH" && r.URL.Path == "/api/v10/channels/44/messages/2222" {
							edits++
							return response(502, "")
						}
					}
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					return response(400, "")
				})
				a.publishNext(t.Context())
				switch tc {
				case "ready":
					if c.Phase != "shared" || c.PlayerMessage != "" {
						t.Fatal("did not recognize recovered player", c.Phase, c.Error)
					}
				case "lost edit response":
					if c.Phase != "retry" || edits != 1 {
						t.Fatal("missing scheduled verification", c.Phase, c.Error)
					}
					time.Sleep(time.Until(c.RetryAt))
					a.publishNext(t.Context())
					if c.Phase != "shared" || edits != 1 {
						t.Fatal("repeated or lost edit", c.Phase, edits, c.Error)
					}
				default:
					if c.Phase != "failed" || edits != 0 || c.PlayerMessage != "2222" {
						t.Fatal("unexpected repair", c.Phase, edits, c.Error)
					}
				}
			})
		})
	}
}

func TestUnavailableMP4DoesNotCreateThread(t *testing.T) {
	a := pendingUpload(t)
	c := a.Clips[0]
	c.Video, c.Session, c.PostAsThread = cloudLink("replay_broken"), "", true
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method == "GET" && r.URL.Path == "/api/v10/channels/44/messages/1234" {
			return response(200, threadCard(false))
		}
		if r.Method == "GET" && r.URL.String() == c.Video {
			return response(200, "not a video")
		}
		t.Errorf("issued request before source was ready: %s %s", r.Method, r.URL)
		return response(400, "")
	})
	a.publishNext(t.Context())
	if c.Phase != "failed" || !strings.Contains(c.Error, "MP4") || c.Video == "" {
		t.Fatal(c.Phase, c.Error)
	}
}
func TestCheckDiscordReplyPlayer(t *testing.T) {
	for _, test := range []string{"delayed", "cancelled", "changed"} {
		t.Run(test, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := testPostApp()
				video := cloudLink("replay_reply")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				posts, checks := 0, 0
				mockHTTP(t, func(r *http.Request) *http.Response {
					switch r.Method + " " + r.URL.Path {
					case "POST /api/v10/channels/44/messages":
						posts++
						checkCloudinaryGallery(t, r, video, false)
						return response(200, cloudGalleryPost(video, false, false))
					case "GET /api/v10/channels/44/messages/2222":
						checks++
						if test == "changed" {
							return response(200, cloudGalleryPost(cloudLink("another"), false, true))
						}
						if checks == 1 {
							return response(200, strings.Replace(cloudGalleryPost(video, false, true), `"width":1920`, `"width":0`, 1))
						}
						return response(200, cloudGalleryPost(video, false, true))
					}
					t.Fatal("unexpected request", r.Method, r.URL)
					return nil
				})
				if test == "cancelled" {
					time.AfterFunc(100*time.Millisecond, cancel)
				}
				err := a.Settings.reply(ctx, testPostEvent("Kill"), []string{video})
				if posts != 1 {
					t.Fatal("expected one reply", posts)
				}
				switch test {
				case "delayed":
					if err != nil || checks != 2 {
						t.Fatal("did not wait for both dimensions", checks, err)
					}
				case "cancelled":
					if err != context.Canceled || checks != 0 {
						t.Fatal("kept checking after cancellation", checks, err)
					}
				case "changed":
					if err == nil || checks != 1 {
						t.Fatal("accepted a different replay", checks, err)
					}
				}
			})
		})
	}
}
