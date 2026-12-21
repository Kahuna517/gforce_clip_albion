package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
)

var endTime = time.Date(2026, 12, 20, 17, 9, 50, 0, time.UTC)

func waiting(id string) *clip {
	return &clip{recording: recording{ID: id, End: endTime, Duration: 20 * time.Second, Phase: "waiting"}}
}

func movie(t *testing.T, dir, name string) string {
	t.Helper()
	return movieAt(t, dir, name, endTime, 1000, 20000)
}

func movieAt(t *testing.T, dir, name string, end time.Time, scale, ticks uint32) string {
	t.Helper()
	data := make([]byte, 36)
	copy(data, "\x00\x00\x00\x24moov\x00\x00\x00\x1cmvhd")
	binary.BigEndian.PutUint32(data[28:], scale)
	binary.BigEndian.PutUint32(data[32:], ticks)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, end, end); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestScanOnlyNewCompletedVideos(t *testing.T) {
	dir := t.TempDir()
	path := movie(t, dir, "Albion Online.DVR.MP4")
	movie(t, dir, "unrelated.tmp")
	if err := os.Mkdir(filepath.Join(dir, "other.mp4"), 0700); err != nil {
		t.Fatal(err)
	}
	s := state{Settings: settings{Folder: dir}}
	scan := func(since, now time.Time, want bool) {
		t.Helper()
		if changed, err := s.scan(since, now); err != nil || changed != want {
			t.Fatal("scan", changed, err)
		}
	}
	since := endTime.Add(-time.Hour)
	now := endTime.Add(time.Minute)
	scan(endTime, now, false)
	scan(since, endTime.Add(time.Second), false)
	f, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	scan(since, now, false)
	f.Close()
	scan(since, now, true)
	scan(since, now, false)
	if len(s.Clips) != 1 || s.Clips[0].Duration != 20*time.Second || s.Clips[0].Phase != "waiting" {
		t.Fatalf("unexpected recordings %+v", s.Clips)
	}
}

func TestPreviewAndLatePost(t *testing.T) {
	kills := []replay.Kill{{ID: 1, Time: endTime.Add(-8 * time.Second)}}
	c := waiting("first")
	s := state{Clips: []*clip{c}}
	if from, _ := s.pollWindow(endTime.Add(settle - 1)); !from.IsZero() || s.match(endTime.Add(settle-1), kills) {
		t.Fatal("matched before delay")
	}
	if s.match(endTime.Add(settle), nil) || c.Phase != "waiting" {
		t.Fatal("stopped looking too early")
	}
	if !s.match(endTime.Add(12*time.Minute), kills) || c.Phase != "preview" {
		t.Fatal("late post missed")
	}
	s.Live = true
	if s.match(endTime.Add(time.Hour), kills) || s.choose(c.ID, 1, &cut{0, 20000}, "Preview") == nil {
		t.Fatal("preview was eligible for live sharing")
	}
	c = waiting("expired")
	s.Clips = append(s.Clips, c)
	if from, expired := s.pollWindow(endTime.Add(expire)); !expired || !from.IsZero() || c.Phase != "missed" {
		t.Fatal("did not expire unmatched clip")
	}
}

func TestChangedRecordingIsNeverPlayedOrUploaded(t *testing.T) {
	dir := t.TempDir()
	path := movie(t, dir, "replay.mp4")
	a := app{state: state{Settings: settings{Folder: dir}}}
	if _, err := a.state.scan(endTime.Add(-time.Hour), endTime.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	c := a.Clips[0]
	if err := os.WriteFile(path, []byte("different video"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.open(dir); err == nil {
		t.Fatal("changed recording was accepted")
	}
	if w := request(&a, "GET", "/media?id="+c.ID, nil); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestAmbiguousKillsAndOverlappingClips(t *testing.T) {
	part := &cut{5000, 18000}
	kills := []replay.Kill{{ID: 1, Time: endTime.Add(-8 * time.Second)}, {ID: 2, Time: endTime.Add(-5 * time.Second)}}
	c := waiting("first")
	s := state{Clips: []*clip{c}, Live: true}
	now := endTime.Add(settle)
	s.match(now, kills)
	if c.Phase != "choose" || len(c.Kills) != 2 || s.choose(c.ID, 3, part, "Invalid") == nil {
		t.Fatal("must choose a real match")
	}
	if err := s.choose(c.ID, 2, part, "Kill two"); err != nil || c.Phase != "ready" || len(c.Kills) != 1 || c.Kills[0].ID != 2 {
		t.Fatal(c, err)
	}
	if s.choose(c.ID, 1, part, "Kill one") == nil {
		t.Fatal("stale choice accepted")
	}
	x, y := waiting("x"), waiting("y")
	s.Clips = append(s.Clips, x, y)
	s.match(now, kills[:1])
	if x.Phase != "choose" || y.Phase != "choose" {
		t.Fatal("overlapping clips should require review")
	}
	if err := s.choose("y", 1, part, "Kill one"); err != nil || x.Phase != "duplicate" || y.Phase != "ready" {
		t.Fatal(x, y, err)
	}
	z := waiting("z")
	s.Clips = append(s.Clips, z)
	s.match(now, kills)
	if z.Phase != "duplicate" || s.choose("z", 1, part, "Kill one") == nil {
		t.Fatal("duplicate share possible")
	}
}

func TestModeChangeCancelsOutstandingClips(t *testing.T) {
	a := app{}
	for _, phase := range []string{"waiting", "ready", "retry", "failed", "choose", "shared"} {
		c := waiting(phase)
		c.Phase = phase
		a.Clips = append(a.Clips, c)
	}
	a.Live = true
	a.setMode(false, endTime)
	if a.Live || !a.since.Equal(endTime) {
		t.Fatal("sharing still on")
	}
	for _, c := range a.Clips {
		if c.Phase != "skipped" && c.Phase != "shared" {
			t.Fatal(c)
		}
	}
}
