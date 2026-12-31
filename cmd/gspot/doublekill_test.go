package main

import (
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

func doubleKillApp(t *testing.T) (*app, *clip, []replay.Kill) {
	t.Helper()
	a := testPostApp()
	a.Settings.Folder = t.TempDir()
	movieAt(t, a.Settings.Folder, "double.mp4", endTime, 1, 60)
	a.scan(endTime.Add(time.Minute))
	a.setAutoPost(true, true, false, endTime.Add(-time.Hour))
	c := a.Clips[0]
	c.PostKillSeconds, c.DetectedVictims = 12, []string{"First", "Second"}
	first, second := testPostEvent("Kill"), testPostEvent("Kill")
	first.Victim, first.Time = "First", endTime.Add(-27*time.Second)
	second.Victim, second.Time = "Second", endTime.Add(-12*time.Second)
	second.ID, second.Message = first.ID+1, "5678"
	return a, c, []replay.Kill{second, first}
}

func restartDoubleKillApp(t *testing.T, a *app) (*app, *clip) {
	t.Helper()
	data, err := json.Marshal(a.state)
	if err != nil {
		t.Fatal(err)
	}
	a = testPostApp()
	if err := json.Unmarshal(data, &a.state); err != nil {
		t.Fatal(err)
	}
	a.restoreReviews(false)
	return a, a.Clips[0]
}

func TestDoubleKillLeavesExistingReviewsAlone(t *testing.T) {
	a, _, kills := doubleKillApp(t)
	// Older automatic saves recorded the loot delay but no detected names.
	old := waiting("earlier")
	old.End, old.Duration = endTime.Add(-10*time.Minute), time.Minute
	old.Phase, old.PostKillSeconds = "choose", 12
	for _, k := range kills {
		k.ID += 10
		k.Message = "old" + k.Message
		k.Time = k.Time.Add(-10 * time.Minute)
		k.Title = suggestedTitle(k)
		old.Kills = append(old.Kills, k)
	}
	a.Clips = append(a.Clips, old)
	a, fresh := restartDoubleKillApp(t, a)
	a.match(endTime.Add(settle), append(kills, old.Kills...))
	if !fresh.Automatic || fresh.Phase != "ready" || len(fresh.Kills) != 2 {
		t.Fatal("new double kill did not qualify", fresh)
	}
	review := a.Clips[1]
	if review.Phase != "choose" || review.Automatic || review.Cut != nil || len(review.Kills) != 2 ||
		len(review.DetectedVictims) != 0 || a.claimed(old.Kills[0].ID) || a.claimed(old.Kills[1].ID) {
		t.Fatal("an existing review was changed or claimed", review)
	}
}

func TestDoubleKillWaitsForBothCards(t *testing.T) {
	a, c, kills := doubleKillApp(t)
	due := c.End.Add(settle)
	if !a.match(due, kills[:1]) || c.Phase != "waiting" || c.Automatic || len(c.Kills) != 1 {
		t.Fatal("first card must not trigger an upload", c)
	}
	a, c = restartDoubleKillApp(t, a)
	if a.match(due.Add(time.Minute), kills[:1]) || len(c.Kills) != 1 || c.Phase != "waiting" {
		t.Fatal("repeated lookup duplicated the first card", c)
	}
	kills[1].Victim = "FIRST"
	a.match(due.Add(2*time.Minute), kills)
	if !c.Automatic || c.Phase != "ready" || len(c.Kills) != 2 || !a.claimed(kills[0].ID) || !a.claimed(kills[1].ID) {
		t.Fatal("late second card did not queue both destinations", c)
	}
	a.setAutoPost(false, true, false, due)
	if c.Phase != "choose" || len(c.Kills) != 2 || c.Automatic || c.Cut != nil {
		t.Fatal("disabling auto-post should restore manual choice", c)
	}
	if err := a.choose(c.ID, kills[0].ID, &cut{10000, 60000}, "My replay"); err != nil || len(c.Kills) != 1 || a.claimed(kills[1].ID) {
		t.Fatal("manual sharing should target only the chosen card", c, err)
	}
}

func TestDoubleKillMissingCardExpiresToReview(t *testing.T) {
	a, c, kills := doubleKillApp(t)
	a.match(c.End.Add(settle), kills[1:])
	if _, changed := a.pollWindow(c.End.Add(expire)); !changed || c.Phase != "choose" || c.Automatic || len(c.Kills) != 1 {
		t.Fatal("lost the one card that passed the channel filter", c)
	}
	a.match(c.End.Add(expire+time.Minute), kills)
	if c.Phase != "choose" || c.Cut != nil {
		t.Fatal("backfilled an expired fight", c)
	}
}

func TestDoubleKillRequiresTwoClearMatches(t *testing.T) {
	for _, scenario := range []string{"manual", "third kill", "assist", "wrong player", "wrong victim", "same event", "same card",
		"missing card", "multiple cards", "overlap first", "overlap last", "claimed", "before opt-in", "preview", "too large"} {
		t.Run(scenario, func(t *testing.T) {
			a, c, kills := doubleKillApp(t)
			want := "choose"
			switch scenario {
			case "manual":
				c.DetectedVictims = nil
			case "third kill":
				c.DetectedVictims = append(c.DetectedVictims, "Third")
			case "assist":
				a.setAutoPost(true, true, true, endTime.Add(-time.Hour))
				kills[1].Role = "Assist"
			case "wrong player":
				kills[0].Killer = "Other"
			case "wrong victim":
				kills[1].Victim = "Other"
			case "same event":
				kills[1].ID = kills[0].ID
			case "same card":
				kills[1].Message = kills[0].Message
			case "missing card":
				kills[1].Message = ""
			case "multiple cards":
				kills[0].MultipleCards = true
			case "overlap first", "overlap last":
				other := waiting("overlap")
				other.Duration = 5 * time.Second
				other.End = kills[0].Time
				if scenario == "overlap first" {
					other.End = kills[1].Time
				}
				a.Clips = append(a.Clips, other)
			case "claimed":
				a.Removed = []removedReplay{{SharedEvent: kills[0].ID}}
			case "before opt-in":
				a.AutoPost.KillsSince = c.End
			case "preview":
				a.Live, want = false, "preview"
			case "too large":
				a.UseCloudinary, c.Size = true, 2*cloudLimit+1
			}
			a.match(c.End.Add(settle), kills)
			if c.Phase != want || c.Automatic || c.Cut != nil {
				t.Fatal("unclear match approved", c)
			}
		})
	}
}

func secondCardJSON(body string) string {
	return strings.NewReplacer("475299809", "475299810", `"1234"`, `"5678"`, `"2222"`, `"6666"`).Replace(body)
}

func TestDoubleKillRepeatedEventOnTwoCardsIsAmbiguous(t *testing.T) {
	a, c, _ := doubleKillApp(t)
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/api/v10/channels/44/messages":
			duplicate := strings.Replace(sampleMessage, `"1234"`, `"9999"`, 1)
			return response(200, "["+secondCardJSON(sampleMessage)+","+sampleMessage+","+duplicate+"]")
		case "/api/gameinfo/events/475299809":
			return response(200, strings.Replace(sampleEvent, "BnKaramT", "First", 1))
		case "/api/gameinfo/events/475299810":
			return response(200, strings.Replace(secondCardJSON(sampleEvent), "BnKaramT", "Second", 1))
		}
		t.Fatal("unexpected lookup", r.URL)
		return nil
	})
	a.poll(t.Context(), c.End.Add(settle))
	if c.Phase != "choose" || len(c.Kills) != 2 || !c.Kills[1].MultipleCards || c.Automatic {
		t.Fatal("two Discord destinations for one event were treated as unique", c)
	}
}

func TestDoubleKillChecksBothThreadsBeforeUploading(t *testing.T) {
	a, c, kills := doubleKillApp(t)
	a.PreferThread = true
	a.match(c.End.Add(settle), kills)
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, threadCard(false))
		case "GET /api/v10/channels/44/messages/5678":
			return response(200, secondCardJSON(threadCard(true)))
		}
		t.Fatal("attempt to upload or post with an occupied second thread", r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "choose" || c.Automatic || c.Video != "" || c.Error != errThreadTaken.Error() || len(c.Kills) != 2 {
		t.Fatal("occupied second thread did not preserve both choices", c)
	}
}

func TestDoubleKillStopBetweenReplies(t *testing.T) {
	a, c, kills := doubleKillApp(t)
	a.match(c.End.Add(settle), kills)
	c.Video = "oneVideo"
	// Switch off automatic posting as the first success is saved.
	a.saveState = func(s *state) error {
		if c.Delivered && s.AutoPost.enabled() {
			a.setAutoPost(false, true, false, time.Now())
		}
		return nil
	}
	posts := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages":
			return response(200, "[]")
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "GET /api/v10/channels/44/messages/5678":
			return response(200, secondCardJSON(sampleMessage))
		case "POST /api/v10/channels/44/messages":
			body, _ := io.ReadAll(r.Body)
			if posts >= 2 || !strings.Contains(string(body), "clip-"+c.Kills[posts].Message) {
				t.Fatal("duplicate or misdirected reply", string(body))
			}
			posts++
			return response(200, "{}")
		}
		t.Fatal("unexpected action", r.Method, r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "failed" || c.Automatic || posts != 1 || !c.Delivered || c.SecondCard.Delivered {
		t.Fatal("automatic posting continued after cancellation", c, posts)
	}
	a, c = restartDoubleKillApp(t, a)
	a.publishNext(t.Context())
	if posts != 1 || a.AutoPost.enabled() {
		t.Fatal("restart resumed the cancelled post")
	}
	if err := a.choose(c.ID, c.Kills[0].ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	a.publishNext(t.Context())
	if c.Phase != "shared" || posts != 2 || !c.SecondCard.Delivered {
		t.Fatal("manual retry did not deliver just the remaining reply", c, posts)
	}
}

func TestDoubleKillYouTubeLostSecondReply(t *testing.T) {
	a, c, kills := doubleKillApp(t)
	a.match(c.End.Add(settle), kills)
	uploads, posts := 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "GET /api/v10/channels/44/messages/5678":
			return response(200, secondCardJSON(sampleMessage))
		case "POST /token":
			return response(200, `{"access_token":"fake"}`)
		case "POST /upload/youtube/v3/videos":
			body, _ := io.ReadAll(r.Body)
			for _, text := range []string{"Double kill", "First", "Second", "475299809", "475299810", "unlisted"} {
				if !strings.Contains(string(body), text) {
					t.Fatal("missing video metadata", text, string(body))
				}
			}
			res := response(200, "")
			res.Header.Set("Location", "https://www.googleapis.com/upload/double")
			return res
		case "PUT /upload/double":
			uploads++
			return response(201, `{"id":"oneVideo","status":{"privacyStatus":"unlisted","uploadStatus":"uploaded"}}`)
		case "POST /api/v10/channels/44/messages":
			posts++
			var body struct {
				Nonce, Content string
				Ref            struct {
					ID string `json:"message_id"`
				} `json:"message_reference"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Content != "https://youtu.be/oneVideo" || body.Nonce != "clip-"+body.Ref.ID {
				t.Fatal("wrong video or repeated Discord nonce", body)
			}
			if posts == 1 && body.Ref.ID == "1234" {
				return response(200, "{}")
			}
			if posts == 2 && body.Ref.ID == "5678" {
				return response(502, "")
			}
			t.Fatal("unexpected reply", body)
		case "GET /api/v10/channels/44/messages":
			return response(200, `[{"timestamp":"2026-12-20T17:21:00Z","author":{"id":"99","bot":true},"content":"https://youtu.be/oneVideo","message_reference":{"message_id":"5678"}}]`)
		}
		t.Fatal("unexpected operation", r.Method, r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "retry" || !c.Delivered || c.SecondCard.Delivered || c.Video != "oneVideo" {
		t.Fatal("did not preserve the first post", c)
	}
	a, c = restartDoubleKillApp(t, a)
	c.RetryAt = time.Time{}
	a.publishNext(t.Context())
	if c.Phase != "shared" || uploads != 1 || posts != 2 || !c.SecondCard.Delivered {
		t.Fatal("repeat upload or missing reply", c, uploads, posts)
	}
	if err := a.removeClip(c.ID, "shared", false); err != nil || !a.claimed(kills[0].ID) || !a.claimed(kills[1].ID) {
		t.Fatal("removal lost duplicate protection for one card", err)
	}
}

func TestDoubleKillCloudinaryBothThreads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, c, kills := doubleKillApp(t)
		a.PreferThread, a.UseCloudinary, a.Cloud = true, true, testCloud
		a.match(c.End.Add(settle), kills)
		a.PreferThread = false
		uploads, posts, archives := 0, 0, 0
		created := map[string]bool{}
		var link string
		var postedAt time.Time
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Host == "api.cloudinary.com" {
				id, data := readCloudUpload(t, r)
				metadata := r.FormValue("context")
				for _, field := range []string{"Double kill", "First & Second", "killboard2=https://killboard-1.com/eu/event/475299810"} {
					if !strings.Contains(metadata, field) {
						t.Fatal("missing Cloudinary metadata", field, metadata)
					}
				}
				uploads++
				link = cloudLink(id)
				return response(200, cloudResult(id, len(data)))
			}
			if r.Host == "res.cloudinary.com" {
				return cloudVideoHeader(t, r, link)
			}
			card := "1234"
			if strings.Contains(r.URL.Path, "/5678") {
				card = "5678"
			}
			forCard := func(body string) string {
				if card == "5678" {
					return secondCardJSON(body)
				}
				return body
			}
			switch r.Method + " " + strings.Replace(r.URL.Path, card, "CARD", 1) {
			case "GET /api/v10/channels/44/messages/CARD":
				return response(200, forCard(threadCard(created[card])))
			case "GET /api/v10/users/@me":
				return response(200, threadBot)
			case "POST /api/v10/channels/44/messages/CARD/threads":
				if created[card] {
					t.Fatal("duplicate thread", card)
				}
				created[card] = true
				return response(201, forCard(threadJSON))
			case "POST /api/v10/channels/CARD/messages":
				posts++
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), link) || !strings.Contains(string(body), fmt.Sprintf(`"nonce":"clip-%s"`, card)) {
					t.Fatal("wrong shared video or wrong card", card, string(body))
				}
				if card == "1234" {
					postedAt = time.Now()
				}
				player := forCard(cloudGalleryPost(link, true, card == "5678"))
				return response(200, strings.Replace(player, "2026-12-20T17:21:00Z", postedAt.Format(time.RFC3339), 1))
			case "GET /api/v10/channels/CARD/messages/2222":
				return response(200, strings.Replace(cloudGalleryPost(link, true, false), "2026-12-20T17:21:00Z", postedAt.Format(time.RFC3339), 1))
			case "GET /api/v10/channels/CARD":
				return response(200, forCard(threadJSON))
			case "GET /api/v10/channels/CARD/messages":
				if card != "1234" || time.Since(postedAt) < playerRefreshAge {
					t.Fatal("checked the wrong player or checked too early", card)
				}
				return response(200, "["+cloudGalleryPost(link, true, true)+"]")
			case "PATCH /api/v10/channels/CARD":
				archives++
				return response(200, forCard(strings.Replace(threadJSON, `"archived":false`, `"archived":true`, 1)))
			case "GET /api/v10/channels/44/messages":
				return response(200, "[]")
			}
			t.Fatal("unexpected operation", r.Method, r.URL)
			return nil
		})
		a.publishNext(t.Context())
		if c.Phase != "retry" || c.PlayerMessage != "2222" || !c.SecondCard.Delivered || posts != 2 || archives != 1 {
			t.Fatal("first player blocked the other thread", c, posts, archives)
		}
		a, c = restartDoubleKillApp(t, a)
		time.Sleep(time.Until(c.RetryAt))
		a.publishNext(t.Context())
		if c.Phase != "shared" || uploads != 1 || posts != 2 || archives != 2 || !c.Delivered || !c.SecondCard.Delivered {
			t.Fatal("double kill was not completed exactly once per card", c, uploads, posts, archives)
		}
	})
}

func TestDoubleKillRefreshesEachReplyAtItsOwnDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, c, kills := doubleKillApp(t)
		a.match(c.End.Add(settle), kills)
		c.Video = cloudLink("replay_two")
		c.PlayerMessage, c.PlayerPosted = "2222", time.Now().Add(-playerRefreshAge)
		c.SecondCard = cardDelivery{PlayerMessage: "6666", PlayerPosted: c.PlayerPosted.Add(15 * time.Second)}
		secondDue := c.SecondCard.PlayerPosted.Add(playerRefreshAge)
		checks := 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v10/users/@me":
				return response(200, threadBot)
			case "GET /api/v10/channels/44/messages/1234":
				return response(200, sampleMessage)
			case "GET /api/v10/channels/44/messages/5678":
				return response(200, secondCardJSON(sampleMessage))
			case "GET /api/v10/channels/44/messages/2222":
				checks++
				return response(200, cloudGalleryPost(c.Video, false, true))
			case "GET /api/v10/channels/44/messages/6666":
				if time.Now().Before(secondDue) {
					t.Fatal("rechecked the second reply too early")
				}
				checks++
				return response(200, secondCardJSON(cloudGalleryPost(c.Video, false, true)))
			}
			t.Fatal("unexpected update or duplicate post", r.Method, r.URL)
			return nil
		})
		a.publishNext(t.Context())
		if !c.Delivered || c.Phase != "retry" || !c.RetryAt.Equal(secondDue) || checks != 1 {
			t.Fatal("first player check lost the second deadline", c)
		}
		if !strings.Contains(request(a, "GET", "/status", nil).Body.String(), `"PlayerCheck":true`) {
			t.Fatal("dashboard omitted the second player check")
		}
		a, c = restartDoubleKillApp(t, a)
		time.Sleep(time.Until(secondDue))
		a.publishNext(t.Context())
		if c.Phase != "shared" || checks != 2 || !c.SecondCard.Delivered {
			t.Fatal("failed to resume the second player check", c)
		}
	})
}

func TestDoubleKillSlowSecondPlayerDoesNotRepost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, c, kills := doubleKillApp(t)
		a.match(c.End.Add(settle), kills)
		c.Video, c.Delivered = cloudLink("replay_two"), true
		c.SecondCard = cardDelivery{PlayerMessage: "6666", PlayerPosted: time.Now().Add(-playerRefreshAge)}
		ready := false
		mockHTTP(t, func(r *http.Request) *http.Response {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v10/users/@me":
				return response(200, threadBot)
			case "GET /api/v10/channels/44/messages/5678":
				return response(200, secondCardJSON(sampleMessage))
			case "GET /api/v10/channels/44/messages/6666":
				player := secondCardJSON(cloudGalleryPost(c.Video, false, ready))
				return response(200, strings.Replace(player, replayDescription, "Kahuna vs Second · Replay", 1))
			}
			t.Fatal("repeated edit, post or upload", r.Method, r.URL)
			return nil
		})
		a.publishNext(t.Context())
		if c.Phase != "retry" || c.Retries != 1 || !c.RetryAt.After(time.Now()) || c.SecondCard.PlayerMessage != "6666" {
			t.Fatal("slow second player lost its pending check", c)
		}
		ready = true
		time.Sleep(time.Until(c.RetryAt))
		a.publishNext(t.Context())
		if c.Phase != "shared" || !c.Delivered || !c.SecondCard.Delivered {
			t.Fatal("second player never completed", c)
		}
	})
}
