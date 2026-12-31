package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gspot/internal/replay"
)

func TestDiscordPaginationAndTrustedEvents(t *testing.T) {
	s := settings{Channel: "44", Author: "55", Player: "DaunVAtake"}
	const url = "https://killboard-1.com/eu/event/475299809"
	for _, bad := range []string{"https://killboard-1.com.evil.example/eu/event/1", url + "/junk", "http://killboard-1.com/eu/event/1", "https://killboard-1.com/us/event/1"} {
		var m message
		if err := json.Unmarshal([]byte(strings.Replace(sampleMessage, url, bad, 1)), &m); err != nil || len(m.eventIDs()) != 0 {
			t.Fatal(bad)
		}
	}
	page := []string{strings.Replace(sampleMessage, `"id":"55"`, `"id":"23"`, 1), strings.Replace(sampleMessage, `"bot":true`, `"bot":false`, 1)}
	for len(page) < 100 {
		page = append(page, fmt.Sprintf(`{"id":"%d","timestamp":"2026-12-20T17:15:00Z"}`, 4000-len(page)))
	}
	requests := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "gameinfo-ams.albiononline.com" {
			requests++
			return response(200, sampleEvent)
		}
		switch r.URL.Query().Get("before") {
		case "":
			return response(200, "["+strings.Join(page, ",")+"]")
		case "3901":
			return response(200, "["+sampleMessage+","+sampleMessage+"]")
		default:
			t.Fatal("wrong cursor", r.URL)
			return nil
		}
	})
	cache := make(map[int64]replay.Event)
	for range 2 {
		kills, err := s.kills(t.Context(), endTime.Add(-time.Minute), cache)
		if err != nil || len(kills) != 1 || kills[0].Role != "Assist" || kills[0].Message != "1234" {
			t.Fatal(kills, err)
		}
	}
	if requests != 1 {
		t.Fatal("duplicate event queries", requests)
	}
}

func TestIncompleteFeedCannotAutoShare(t *testing.T) {
	a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55", Player: "Kahuna"}, Clips: []*clip{waiting("new")}}, cache: make(map[int64]replay.Event)}
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "discord.com" {
			return response(200, "["+sampleMessage+","+strings.Replace(sampleMessage, "475299809", "42", 1)+"]")
		}
		if strings.HasSuffix(r.URL.Path, "/42") {
			return response(503, "")
		}
		return response(200, sampleEvent)
	})
	a.poll(t.Context(), endTime.Add(settle))
	if a.Clips[0].Phase != "waiting" || a.pollError == "" {
		t.Fatal("partial results were treated as unique")
	}
}

func TestYouTubeUploadRejection(t *testing.T) {
	for _, tc := range []struct{ reason, hint string }{
		{"uploadLimitExceeded", " · YouTube says this channel has reached its daily upload limit"},
		{"invalidTitle", " · YouTube rejected the video title"},
		{"invalidDescription", " · YouTube rejected the video description"},
		{"invalidVideoMetadata", " · YouTube rejected the video details"},
		{"unknown-private-value", ""},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			mockHTTP(t, func(r *http.Request) *http.Response {
				return response(400, fmt.Sprintf(`{"error":{"message":"private response","errors":[{"reason":%q}]}}`, tc.reason))
			})
			_, err := startUpload(t.Context(), "test", []replay.Kill{{Title: "Test video"}}, 1000)
			if err == nil || err.Error() != "www.googleapis.com: 400 Bad Request"+tc.hint {
				t.Fatal(err)
			}
		})
	}
}

func TestResumeUpload(t *testing.T) {
	const size = 4<<20 + 11
	source := make([]byte, size)
	copy(source, []byte("ab"))
	copy(source[size-3:], "end")
	calls := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		calls++
		if r.Header.Get("Authorization") != "Bearer token" || r.Method != "PUT" {
			t.Fatal("unauthorized upload")
		}
		switch calls {
		case 1:
			if r.Header.Get("Content-Range") != "bytes */4194315" || r.ContentLength != 0 {
				t.Fatal("missing status probe", r.Header)
			}
			res := response(308, "")
			res.Header.Set("Range", "bytes=0-1")
			return res
		case 2:
			if r.Header.Get("Content-Range") != "bytes 2-4194305/4194315" || r.ContentLength != 4<<20 {
				t.Fatal(r.Header, r.ContentLength)
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(data, source[2:4194306]) {
				t.Fatal("first chunk", err)
			}
			res := response(308, "")
			res.Header.Set("Range", "bytes=0-4194305")
			return res
		case 3:
			data, err := io.ReadAll(r.Body)
			if r.Header.Get("Content-Range") != "bytes 4194306-4194314/4194315" || r.ContentLength != 9 || err != nil || !bytes.Equal(data, source[4194306:]) {
				t.Fatal("last chunk", err, r.Header)
			}
			return response(201, `{"id":"test-video","status":{"privacyStatus":"unlisted","uploadStatus":"processed"}}`)
		default:
			t.Fatal("extra upload")
			return nil
		}
	})
	var sent int64
	id, err := upload(t.Context(), "https://www.googleapis.com/upload", "token", bytes.NewReader(source), size, true, func(n int64) { sent = n })
	if err != nil || id != "test-video" || sent != 4194306 || calls != 3 {
		t.Fatal(id, err, sent, calls)
	}
}

func TestUploadChecksResumeInstructions(t *testing.T) {
	for _, value := range []string{"bytes=0-1", "1", "bytes=3-5"} {
		t.Run(value, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				mockHTTP(t, func(r *http.Request) *http.Response {
					if r.Header.Get("Content-Range") == "bytes */5" {
						res := response(308, "")
						res.Header.Set("Range", value)
						res.Header.Set("Retry-After", "4")
						return res
					}
					if value != "bytes=0-1" || r.Header.Get("Content-Range") != "bytes 2-4/5" || time.Since(start) < 4*time.Second {
						t.Error("sent bytes against resume instructions", r.Header.Get("Content-Range"), time.Since(start))
					}
					return response(201, `{"id":"done","status":{"privacyStatus":"unlisted","uploadStatus":"processed"}}`)
				})
				_, err := upload(t.Context(), "https://www.googleapis.com/upload", "token", strings.NewReader("abcde"), 5, true, func(int64) {})
				if (err == nil) != (value == "bytes=0-1") {
					t.Fatal("incorrect range handling", value, err)
				}
			})
		})
	}
}

func TestPrivateVideoAndChangedPostAreRejected(t *testing.T) {
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "discord.com" {
			return response(200, sampleMessage)
		}
		return response(201, `{"id":"test-id","status":{"privacyStatus":"private","uploadStatus":"uploaded"}}`)
	})
	_, err := upload(t.Context(), "https://www.googleapis.com/upload", "token", strings.NewReader("x"), 1, false, func(int64) {})
	if err == nil {
		t.Fatal("accepted private video")
	}
	s := settings{Channel: "44", Author: "55"}
	if _, err := s.verifiedCard(t.Context(), replay.Kill{ID: 99, Message: "1234"}); err == nil {
		t.Fatal("accepted changed post")
	}
}

func TestRetryFindsExistingReplyAfterRestart(t *testing.T) {
	k := replay.Kill{ID: 475299809, Message: "1234", Time: endTime.Add(-8 * time.Second)}
	c := &clip{recording: recording{ID: "recovered", Phase: "ready", Kills: []replay.Kill{k}, Video: "video-id"}}
	a := app{state: state{Live: true, Settings: settings{Channel: "44", Author: "55"}, Clips: []*clip{c}}, saveState: func(*state) error { return nil }}
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method != "GET" {
			t.Fatal("duplicate Discord reply")
		}
		if strings.HasSuffix(r.URL.Path, "/1234") {
			return response(200, sampleMessage)
		}
		return response(200, `[{"timestamp":"2026-12-20T17:21:00Z","author":{"id":"99","bot":true},"content":"https://youtu.be/video-id","message_reference":{"message_id":"1234"}}]`)
	})
	a.publishNext(t.Context())
	if c.Phase != "shared" {
		t.Fatal(c.Phase, c.Error)
	}
}
