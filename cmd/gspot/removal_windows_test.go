package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gspot/internal/replay"
)

func removalApp(t *testing.T) (*app, *clip, string) {
	t.Helper()
	a := testPostApp()
	a.Settings.Folder, a.trimDir = t.TempDir(), t.TempDir()
	path := movie(t, a.Settings.Folder, "Тест видео.DVR.mp4")
	a.scan(endTime.Add(time.Minute))
	if len(a.Clips) != 1 || a.Clips[0].Original == (fileIdentity{}) {
		t.Fatal("missing clip or identity", a.scanError)
	}
	return a, a.Clips[0], path
}

func removeRequest(a *app, c *clip, deleteVideo bool) int {
	return request(a, "POST", "/remove", map[string]any{"ID": c.ID, "phase": c.Phase, "deleteVideo": deleteVideo, "confirmed": deleteVideo}).Code
}

func TestRemoveCardKeepsOriginalAndStopsWork(t *testing.T) {
	for _, phase := range []string{"waiting", "missed", "invalid", "skipped", "preview", "duplicate", "choose", "ready", "retry", "failed", "shared"} {
		t.Run(phase, func(t *testing.T) {
			a, c, path := removalApp(t)
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			k := testPostEvent("Kill")
			c.Phase = phase
			if phase == "shared" || phase == "ready" || phase == "retry" || phase == "failed" || phase == "choose" {
				c.Kills = []replay.Kill{k}
			}
			if phase == "shared" {
				c.Video = "online-id"
			}
			if phase == "retry" {
				c.Session = "pending"
				c.Cut = &cut{10, 5000}
			}
			var saved []byte
			a.saveState = func(s *state) (err error) { saved, err = json.Marshal(s); return err }
			mockHTTP(t, func(r *http.Request) *http.Response {
				t.Fatal("removal published a replay or touched online content")
				return nil
			})
			if removeRequest(a, c, false) != 200 || len(a.Clips) != 0 || a.claimed(k.ID) != (phase == "shared") {
				t.Fatal("wrong removal state")
			}
			a.publishNext(t.Context())
			a.poll(t.Context(), endTime.Add(settle))
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
				t.Fatal("original changed", err)
			}
			if w := request(a, "GET", "/media?id="+c.ID, nil); w.Code != 404 {
				t.Fatal("removed media still available")
			}
			if strings.Contains(request(a, "GET", "/status", nil).Body.String(), c.Name) {
				t.Fatal("removed card still visible")
			}
			if removeRequest(a, c, true) != 400 {
				t.Fatal("could delete after removal")
			}
			var reloaded state
			if err := json.Unmarshal(saved, &reloaded); err != nil {
				t.Fatal(err)
			}
			if reloaded.claimed(k.ID) != (phase == "shared") {
				t.Fatal("lost duplicate protection")
			}
			if changed, err := reloaded.scan(time.Time{}, endTime.Add(time.Minute)); changed || err != nil || len(reloaded.Clips) != 0 {
				t.Fatal("removed clip reappeared", err)
			}
			movieAt(t, a.Settings.Folder, c.Name, endTime.Add(time.Minute), 1000, 20000)
			if changed, err := reloaded.scan(time.Time{}, endTime.Add(2*time.Minute)); !changed || err != nil || len(reloaded.Clips) != 1 {
				t.Fatal("new recording hidden", err)
			}
		})
	}
}

func TestRemoveUploadedReplayKeepsDuplicateProtection(t *testing.T) {
	a, c, _ := removalApp(t)
	k := testPostEvent("Kill")
	c.Phase, c.Video, c.Kills = "retry", cloudLink("replay_done"), []replay.Kill{k}
	if removeRequest(a, c, false) != 200 {
		t.Fatal("could not stop pending Discord work")
	}
	other := waiting("overlap")
	a.Clips = append(a.Clips, other)
	a.match(endTime.Add(settle), []replay.Kill{k})
	if other.Phase != "duplicate" {
		t.Fatal("already uploaded event could be shared twice")
	}
}
func TestDeleteOnlyConfirmedOriginalAndCut(t *testing.T) {
	a, c, path := removalApp(t)
	neighbor := movie(t, a.Settings.Folder, "Keep.mp4")
	a.scan(endTime.Add(time.Minute))
	c.Phase, c.Session, c.Cut = "failed", "private-upload", &cut{10, 5000}
	c.Kills = []replay.Kill{testPostEvent("Kill")}
	trim := movie(t, a.trimDir, c.ID+".mp4")
	mockHTTP(t, func(r *http.Request) *http.Response { t.Fatal("unexpected external action"); return nil })
	for _, bad := range []map[string]any{
		{"id": c.ID, "phase": c.Phase, "deleteVideo": true},
		{"id": c.ID, "phase": c.Phase, "confirmed": true},
		{"id": c.ID, "phase": "choose", "deleteVideo": true, "confirmed": true},
		{"id": neighbor, "phase": "waiting", "deleteVideo": true, "confirmed": true},
		{"name": c.Name, "phase": c.Phase, "deleteVideo": true, "confirmed": true},
	} {
		if request(a, "POST", "/remove", bad).Code != 400 {
			t.Fatal("unsafe request accepted")
		}
	}
	a.active = c.ID
	if removeRequest(a, c, true) != 400 || removeRequest(a, c, false) != 400 {
		t.Fatal("removed active upload")
	}
	a.active = ""
	for _, p := range []string{path, trim, neighbor} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("premature deletion")
		}
	}
	if removeRequest(a, c, true) != 200 {
		t.Fatal("delete failed")
	}
	if len(a.Clips) != 1 || a.Clips[0].Name != "Keep.mp4" {
		t.Fatal("wrong card")
	}
	for _, p := range []string{path, trim} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("file still present", p, err)
		}
	}
	if _, err := os.Stat(neighbor); err != nil {
		t.Fatal("neighbor missing")
	}
}

func TestDeleteRejectsMissingBusyOrReplacedFile(t *testing.T) {
	for _, scenario := range []string{"moved", "busy", "replacement", "other folder", "edited", "invalid name", "no identity"} {
		t.Run(scenario, func(t *testing.T) {
			a, c, path := removalApp(t)
			var other string
			switch scenario {
			case "moved":
				other = path + ".moved"
				if err := os.Rename(path, other); err != nil {
					t.Fatal(err)
				}
				path = other
			case "busy":
				f, err := openClip(path)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
			case "replacement":
				other = path + ".moved"
				if err := os.Rename(path, other); err != nil {
					t.Fatal(err)
				}
				movie(t, a.Settings.Folder, c.Name) // exact filename, size, and timestamp
			case "other folder":
				a.Settings.Folder = t.TempDir()
				other = movie(t, a.Settings.Folder, c.Name)
			case "edited":
				if err := os.Chtimes(path, endTime.Add(time.Second), endTime.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
			case "invalid name":
				c.Name = `..\other.mp4`
			case "no identity":
				c.Original = fileIdentity{}
			}
			if removeRequest(a, c, true) != 400 || len(a.Clips) != 1 || len(a.Removed) != 0 {
				t.Fatal("unsafe deletion accepted")
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("file lost")
			}
			if other != "" {
				if _, err := os.Stat(other); err != nil {
					t.Fatal("second file lost")
				}
			}
			if removeRequest(a, c, false) != 200 {
				t.Fatal("could not dismiss card")
			}
		})
	}
}

func TestUpgradeIdentifiesExistingMatches(t *testing.T) {
	a, c, _ := removalApp(t)
	original := c.Original
	c.Original = fileIdentity{}
	changed := &clip{recording: c.recording}
	changed.Size++
	a.Clips = append(a.Clips, changed)
	if !a.identifyExistingClips() || c.Original != original || changed.Original != (fileIdentity{}) || a.identifyExistingClips() {
		t.Fatal("incorrect original binding")
	}
	if removeRequest(a, c, true) != 200 {
		t.Fatal("existing verified video could not be deleted")
	}
}

func TestRejectUnsafeReplayNames(t *testing.T) {
	for _, name := range []string{"", `..\file.mp4`, "../test.mp4", "C:video.mp4", "a:video.mp4", "file.mp4.exe", "CON.mp4", `C:\test.mp4`} {
		r := recording{Name: name}
		if r.validName() {
			t.Fatal("accepted", name)
		}
	}
}
