package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gspot/internal/replay"
)

// A valid MP4 free box exercises the real size threshold without needing
// a slow 100 MB encode or a network connection.
func largeRecording(t *testing.T, gop int) (*app, *clip) {
	t.Helper()
	a := testPostApp()
	a.Settings.Folder, a.trimDir = t.TempDir(), t.TempDir()
	a.UseCloudinary, a.Cloud = true, testCloud
	path := filepath.Join(a.Settings.Folder, "large replay.mp4")
	out, err := exec.Command("ffmpeg.exe", "-nostdin", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo",
		"-t", "4", "-c:v", "libx264", "-g", fmt.Sprint(gop), "-sc_threshold", "0", "-bf", "0", "-c:a", "aac", path).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	box := []byte{0, 0, 0, 0, 'f', 'r', 'e', 'e'}
	binary.BigEndian.PutUint32(box, uint32(cloudLimit+1-info.Size()))
	if _, err = f.WriteAt(box, info.Size()); err == nil {
		err = f.Truncate(cloudLimit + 1)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, endTime, endTime); err != nil {
		t.Fatal(err)
	}
	a.scan(endTime.Add(time.Minute))
	if len(a.Clips) != 1 || a.Clips[0].Size != cloudLimit+1 || a.Clips[0].Phase != "waiting" {
		t.Fatal("expected an oversized MP4", a.scanError)
	}
	return a, a.Clips[0]
}

func splitPlayer(videos []string, thread, ready bool) string {
	single := cloudGalleryPost(videos[0], thread, true)
	start := strings.Index(single, `{"description"`)
	end := strings.Index(single, `]}]`)
	second := cloudGalleryPost(videos[1], thread, ready)
	secondItem := second[strings.Index(second, `{"description"`):strings.Index(second, `]}]`)]
	return single[:start] + strings.Replace(single[start:end], replayDescription, replayDescription+" · Part 1 of 2", 1) + "," +
		strings.Replace(secondItem, replayDescription, replayDescription+" · Part 2 of 2", 1) + single[end:]
}

func TestCloudinarySplitRetryOnTwoKillCards(t *testing.T) {
	a, c := largeRecording(t, 15)
	first, second := testPostEvent("Kill"), testPostEvent("Kill")
	first.Time, first.Victim = endTime.Add(-3*time.Second), "First"
	second.Time, second.Victim = endTime.Add(-time.Second), "Second"
	second.ID, second.Message = first.ID+1, "5678"
	c.DetectedVictims = []string{"First", "Second"}
	a.setAutoPost(true, true, false, endTime.Add(-time.Hour))
	a.match(endTime.Add(settle), []replay.Kill{second, first})
	if !c.Automatic || c.Phase != "ready" || len(c.Kills) != 2 || c.trimmed() {
		t.Fatal("oversized double kill did not qualify", c)
	}
	var urls []string
	var secondBytes []byte
	uploads, posts, checks := 0, 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Host {
		case "api.cloudinary.com":
			id, data := readCloudUpload(t, r)
			uploads++
			part := min(uploads, 2)
			if id != fmt.Sprintf("%s_part%d", c.Session, part) ||
				!strings.Contains(r.FormValue("context"), fmt.Sprintf("Part %d of 2", part)) ||
				!strings.Contains(r.FormValue("context"), "killboard2=") || len(data) > cloudLimit {
				t.Fatal("incorrect part or metadata", id, uploads)
			}
			duration, err := replay.Duration(bytes.NewReader(data), int64(len(data)))
			if err != nil || (duration-2*time.Second).Abs() > 100*time.Millisecond {
				t.Fatal("not a playable half", duration, err)
			}
			if uploads == 2 {
				secondBytes = data
				return response(503, "")
			}
			if uploads == 3 && !bytes.Equal(secondBytes, data) {
				t.Fatal("second part changed on retry")
			}
			urls = append(urls, cloudLink(id))
			return response(200, cloudResult(id, len(data)))
		case "res.cloudinary.com":
			if len(urls) != 2 {
				t.Fatal("checked a partial upload")
			}
			checks++
			return cloudVideoHeader(t, r, urls[(checks-1)%2])
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "GET /api/v10/channels/44/messages/5678":
			return response(200, secondCardJSON(sampleMessage))
		case "POST /api/v10/channels/44/messages":
			var body struct {
				Components []discordComponent
				Nonce      string
			}
			if len(urls) != 2 || posts >= 2 || json.NewDecoder(r.Body).Decode(&body) != nil ||
				body.Nonce != "clip-"+c.Kills[posts].Message || len(body.Components) != 1 || len(body.Components[0].Items) != 2 {
				t.Fatal("missing or duplicate gallery", posts, body)
			}
			for i, item := range body.Components[0].Items {
				if item.Media.URL != urls[i] || !strings.HasSuffix(item.Description, fmt.Sprintf("Part %d of 2", i+1)) {
					t.Fatal("wrong replay part or order", item)
				}
			}
			posts++
			player := splitPlayer(urls, false, true)
			if posts == 2 {
				player = secondCardJSON(player)
			}
			return response(200, player)
		}
		t.Fatal("unexpected action", r.Method, r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "retry" || c.Video != "" || c.Split == nil || c.Split.FirstURL != urls[0] || posts != 0 ||
		!strings.Contains(request(a, "GET", "/status", nil).Body.String(), `"PartOneUploaded":true`) {
		t.Fatal("partial upload was published or lost", c)
	}
	trimDir, session := a.trimDir, c.Session
	a, c = restartDoubleKillApp(t, a)
	a.trimDir = trimDir
	// A retry uses the exact two files, without needing FFmpeg again.
	t.Setenv("PATH", t.TempDir())
	c.RetryAt = time.Time{}
	a.publishNext(t.Context())
	if c.Phase != "shared" || uploads != 3 || checks != 4 || posts != 2 || c.Split != nil || c.Session != "" ||
		c.Video != urls[0] || c.SecondVideo != urls[1] || !strings.Contains(c.SecondVideo, session+"_part2.mp4") {
		t.Fatal("unexpected final delivery", c, uploads, posts, checks)
	}
	if left, err := os.ReadDir(trimDir); err != nil || len(left) != 0 {
		t.Fatal("temporary parts left behind", left, err)
	}
	if f, err := c.open(a.Settings.Folder); err != nil {
		t.Fatal("original recording changed", err)
	} else {
		f.Close()
	}
	a, c = restartDoubleKillApp(t, a)
	status := request(a, "GET", "/status", nil).Body.String()
	if !strings.Contains(status, urls[0]) || !strings.Contains(status, urls[1]) || c.Phase != "shared" {
		t.Fatal("dashboard lost a part after restart")
	}
}

func TestCloudinaryOversizedSoloAutoPostInOneThread(t *testing.T) {
	a, c := largeRecording(t, 30)
	a.PreferThread = true
	a.setAutoPost(true, true, false, endTime.Add(-time.Hour))
	kill := testPostEvent("Kill")
	kill.Time = endTime.Add(-time.Second)
	a.match(endTime.Add(settle), []replay.Kill{kill})
	if !c.Automatic || c.Phase != "ready" || !c.PostAsThread {
		t.Fatal("oversized solo replay did not qualify", c)
	}
	var urls []string
	checks, threads, posts, archives := 0, 0, 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		switch r.Host {
		case "api.cloudinary.com":
			id, data := readCloudUpload(t, r)
			if len(urls) >= 2 || !strings.HasSuffix(id, fmt.Sprintf("_part%d", len(urls)+1)) {
				t.Fatal("wrong asset", id)
			}
			urls = append(urls, cloudLink(id))
			return response(200, cloudResult(id, len(data)))
		case "res.cloudinary.com":
			checks++
			return cloudVideoHeader(t, r, urls[checks-1])
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v10/channels/44/messages/1234":
			return response(200, threadCard(false))
		case "GET /api/v10/users/@me":
			return response(200, threadBot)
		case "POST /api/v10/channels/44/messages/1234/threads":
			if len(urls) != 2 || checks != 2 {
				t.Fatal("started thread before both parts were available")
			}
			threads++
			return response(201, threadJSON)
		case "POST /api/v10/channels/1234/messages":
			var body message
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.matchesReplay(urls) || !body.hasDescriptions(replayDescription) {
				t.Fatal("wrong pair of links", err)
			}
			posts++
			return response(200, splitPlayer(urls, true, true))
		case "PATCH /api/v10/channels/1234":
			archives++
			return response(200, strings.Replace(threadJSON, `"archived":false`, `"archived":true`, 1))
		case "GET /api/v10/channels/44/messages":
			return response(200, "[]")
		}
		t.Fatal("unexpected action", r.Method, r.URL)
		return nil
	})
	a.publishNext(t.Context())
	a.publishNext(t.Context())
	if c.Phase != "shared" || threads != 1 || posts != 1 || archives != 1 || !c.Delivered || c.Video != urls[0] || c.SecondVideo != urls[1] {
		t.Fatal("expected one thread with two playable parts", c, threads, posts, archives)
	}
}

func TestCloudinarySplitNeedsTwoPlayableParts(t *testing.T) {
	a, c := largeRecording(t, 300)
	k := testPostEvent("Kill")
	k.Time = endTime.Add(-time.Second)
	a.match(c.End.Add(settle), []replay.Kill{k})
	if err := a.choose(c.ID, k.ID, &cut{EndMS: c.Duration.Milliseconds()}, "Large replay"); err != nil {
		t.Fatal(err)
	}
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method == "GET" && r.URL.Path == "/api/v10/channels/44/messages/1234" {
			return response(200, sampleMessage)
		}
		t.Fatal("uploaded without two playable parts", r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "choose" || c.Error != errSplitFailed.Error() || c.Session != "" || c.Split != nil {
		t.Fatal("recording with no second keyframe was not held", c)
	}
	if left, err := os.ReadDir(a.trimDir); err != nil || len(left) != 0 {
		t.Fatal("incomplete files left behind", left, err)
	}
}

func TestSplitGalleryRequiresBothPartsInOrder(t *testing.T) {
	videos := []string{cloudLink("replay_one"), cloudLink("replay_two")}
	var gallery message
	if err := json.Unmarshal([]byte(splitPlayer(videos, false, false)), &gallery); err != nil {
		t.Fatal(err)
	}
	if !gallery.matchesReplay(videos) || gallery.playerReady() || gallery.matchesReplay(videos[:1]) ||
		gallery.matchesReplay([]string{videos[1], videos[0]}) || gallery.matchesReplay([]string{videos[0], videos[0]}) {
		t.Fatal("wrong or unfinished gallery accepted")
	}
	gallery.Components[0].Items = gallery.Components[0].Items[:1]
	if gallery.matchesReplay(videos) {
		t.Fatal("a missing second player counted as a complete post")
	}
}

func TestCloudinarySplitManualRetryRejectsChangedPart(t *testing.T) {
	a, c := largeRecording(t, 30)
	k := testPostEvent("Kill")
	k.Time = endTime.Add(-time.Second)
	a.match(c.End.Add(settle), []replay.Kill{k})
	if err := a.choose(c.ID, k.ID, &cut{EndMS: c.Duration.Milliseconds()}, "Large replay"); err != nil {
		t.Fatal(err)
	}
	uploads := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Method == "GET" && r.URL.Path == "/api/v10/channels/44/messages/1234" {
			return response(200, sampleMessage)
		}
		if r.Host == "api.cloudinary.com" {
			id, data := readCloudUpload(t, r)
			uploads++
			if uploads == 1 {
				return response(200, cloudResult(id, len(data)))
			}
			if uploads == 2 {
				return response(503, "")
			}
		}
		t.Fatal("sent changed data or a partial replay", r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "retry" || c.Split == nil || c.Split.FirstURL == "" {
		t.Fatal("failed to hold the second upload", c)
	}
	if err := os.WriteFile(a.partPath(c.ID, 2), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	c.RetryAt = time.Time{}
	a.publishNext(t.Context())
	if c.Phase != "failed" || c.Error != errSplitChanged.Error() || uploads != 2 || c.Video != "" {
		t.Fatal("changed split did not stop the upload", c)
	}
	if err := a.removeClip(c.ID, "failed", false); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(a.trimDir); err != nil || len(files) != 0 {
		t.Fatal("removing the pending upload left temporary parts", files, err)
	}
}

func TestSplitGalleryRefreshKeepsOrder(t *testing.T) {
	for _, changed := range []bool{false, true} {
		a := testPostApp()
		videos := []string{cloudLink("replay_one"), cloudLink("replay_two")}
		post := discordPost{Kill: testPostEvent("Kill"), Videos: videos, PlayerMessage: "2222"}
		checks, edits := 0, 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			if r.Host == "res.cloudinary.com" {
				checks++
				return cloudVideoHeader(t, r, videos[checks-1])
			}
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v10/channels/44/messages/2222":
				body := splitPlayer(videos, false, false)
				if changed {
					body = strings.Replace(body, "Part 2 of 2", "Changed by another user", 1)
				}
				return response(200, body)
			case "PATCH /api/v10/channels/44/messages/2222":
				var gallery message
				gallery.Flags = componentsV2
				if err := json.NewDecoder(r.Body).Decode(&gallery); err != nil || !gallery.matchesReplay(videos) || !gallery.hasDescriptions("Kahuna vs Enemy · Replay") {
					t.Fatal("refresh changed gallery order", err)
				}
				edits++
				return response(200, strings.ReplaceAll(splitPlayer(videos, false, true), replayDescription, "Kahuna vs Enemy · Replay"))
			}
			t.Fatal("unexpected gallery operation", r.URL)
			return nil
		})
		err := a.Settings.refreshPlayer(t.Context(), &post, "99")
		if changed && (!errors.Is(err, errPlayerChanged) || checks != 0 || edits != 0) {
			t.Fatal("edited an altered gallery", err)
		}
		if !changed && (err != nil || checks != 2 || edits != 1) {
			t.Fatal("did not refresh both links", err)
		}
	}
}

func TestSplitGalleryWaitsForSecondPlayer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		videos := []string{cloudLink("replay_one"), cloudLink("replay_two")}
		a := testPostApp()
		post := discordPost{Kill: testPostEvent("Kill"), Videos: videos, PostAsThread: true}
		thread := replayThread{ID: "1234", OwnerID: "99"}
		posts, checks := 0, 0
		mockHTTP(t, func(r *http.Request) *http.Response {
			switch r.Method + " " + r.URL.Path {
			case "POST /api/v10/channels/1234/messages":
				posts++
				return response(200, splitPlayer(videos, true, false))
			case "GET /api/v10/channels/1234/messages/2222":
				checks++
				return response(200, splitPlayer(videos, true, false))
			case "GET /api/v10/channels/1234/messages":
				return response(200, "["+splitPlayer(videos, true, true)+"]")
			}
			t.Fatal("unexpected thread operation", r.Method, r.URL)
			return nil
		})
		err := a.Settings.postInThread(t.Context(), thread, &post, false)
		pending, ok := errors.AsType[*pendingPlayer](err)
		if !ok || pending.id != "2222" || checks == 0 {
			t.Fatal("did not wait for both players", err)
		}
		post.PlayerMessage = pending.id
		if err := a.Settings.postInThread(t.Context(), thread, &post, true); err != nil || posts != 1 {
			t.Fatal("resent or lost a two-part thread", posts, err)
		}
	})
}
