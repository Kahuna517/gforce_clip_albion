package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gspot/internal/replay"
)

func TestMinimumPvPFameSetting(t *testing.T) {
	var stored []byte
	a := &app{saveState: func(s *state) (err error) {
		stored, err = json.Marshal(s)
		return err
	}}
	if err := json.Unmarshal([]byte(`{"PacketCaptureMode":"auto","PostKillSeconds":21}`), &a.state); err != nil {
		t.Fatal(err)
	}
	a.capture = captureStatus{Linked: true, Due: endTime.Add(12 * time.Second)}
	active := a.capture
	check := func(want uint32) {
		t.Helper()
		w := request(a, "GET", "/status", nil)
		var got struct{ MinPvPFame *uint32 }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.MinPvPFame == nil || *got.MinPvPFame != want {
			t.Fatal("wrong personal threshold on dashboard", w.Body, err)
		}
		if a.capture != active || a.CaptureMode != autoSave || a.PostKillSeconds != 21 {
			t.Fatal("changed the active capture session")
		}
	}
	check(0)
	for _, invalid := range []any{nil, -1, 0.1, "100000", 4294967296, true} {
		w := request(a, "POST", "/capture-fame", map[string]any{"minPvPFame": invalid})
		if w.Code != 400 || stored != nil {
			t.Fatal("accepted invalid PvP fame setting", invalid, w.Code)
		}
	}
	for _, want := range []uint32{1, 100000, 146124, 4294967295, 0} {
		w := request(a, "POST", "/capture-fame", map[string]uint32{"minPvPFame": want})
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		check(want)
		var restored state
		if err := json.Unmarshal(stored, &restored); err != nil || restored.MinPvPFame != want {
			t.Fatal("minimum lost on restart", err)
		}
	}
}

func TestRunningReaderUsesAppliedMinimumOnNextKill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &app{state: state{CaptureMode: detectOnly}, saveState: func(*state) error { return nil }}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events := make(chan packetEvent)
		go a.watchKills(ctx, "", events, captureStatus{Linked: true, Listening: true})
		gain := uint32(40_434)
		kill := func(victim string, minimum uint32) captureStatus {
			t.Helper()
			w := request(a, "POST", "/capture-fame", map[string]uint32{"minPvPFame": minimum})
			if w.Code != 200 {
				t.Fatal(w.Body)
			}
			events <- packetEvent{Type: "kill", At: time.Now().UnixMilli(), Victim: victim, PvPFame: &gain}
			synctest.Wait()
			var data struct{ Capture captureStatus }
			if err := json.Unmarshal(request(a, "GET", "/status", nil).Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			return data.Capture
		}
		s := kill("Below", 100000)
		if !s.Linked || s.Skipped == nil || s.Skipped.Victim != "Below" || *s.Skipped.PvPFame != gain || !s.Last.IsZero() {
			t.Fatal("filter was not applied", s)
		}
		s = kill("Exact", gain)
		if !s.Linked || s.Skipped != nil || s.Victim != "Exact" || !s.Due.IsZero() || *s.PvPFame != gain {
			t.Fatal("new minimum required a restart", s)
		}
	})
}

func TestPvPFameGateBeforeNVIDIA(t *testing.T) {
	for _, test := range []struct {
		name    string
		minimum uint32
		field   string
		save    bool
	}{
		{"old profile, reader has no reward", 0, "", true},
		{"disabled, zero", 0, `,"pvpFame":0`, true},
		{"below", 100000, `,"pvpFame":99999`, false},
		{"display bonus cannot lift base fame over threshold", 100000, `,"pvpFame":97416,"bonus":48708`, false},
		{"exact", 100000, `,"pvpFame":100000`, true},
		{"above", 100000, `,"pvpFame":146124`, true},
		{"missing", 100000, "", false},
		{"unconfirmed", 100000, `,"pvpFame":null`, false},
		{"no reward", 1, `,"pvpFame":0`, false},
		{"other fields do not count", 100000, `,"totalFame":146124,"bonus":48708`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var e packetEvent
			if err := json.Unmarshal([]byte(`{"type":"kill","victim":"Rival"`+test.field+"}"), &e); err != nil {
				t.Fatal(err)
			}
			e.At = endTime.UnixMilli()
			s := captureSession{minPvPFame: test.minimum}
			s.focus(gameWindow())
			if err := s.receive(e, endTime, 15*time.Second); err != nil {
				t.Fatal(err)
			}
			if test.save != !s.Due.IsZero() || test.save != (s.Skipped == nil) {
				t.Fatalf("status: %+v", s.captureStatus)
			}
			calls := 0
			mockHTTP(t, func(r *http.Request) *http.Response {
				switch r.Header.Get("Mcp-Name") {
				case "nvapp_overlay_get_status":
					return response(200, replayEnabled)
				case "nvapp_overlay_capture":
					calls++
					return response(200, saveAccepted)
				}
				t.Fatal("unexpected external action", r.URL)
				return nil
			})
			if err := s.request(t.Context(), t.TempDir(), endTime.Add(20*time.Second), gameWindow); err != nil {
				t.Fatal(err)
			}
			if (test.save && calls != 1) || (!test.save && calls != 0) {
				t.Fatal("unexpected NVIDIA saves", calls)
			}
		})
	}
}

func TestPvPFameIsPerKillAndPreservesEarlierSave(t *testing.T) {
	s := captureSession{minPvPFame: 100000, replayLength: time.Minute}
	s.focus(gameWindow())
	delay := 15 * time.Second
	hit := func(seconds int, victim string, amount uint32) {
		s.observe(endTime.Add(time.Duration(seconds)*time.Second), victim, delay, &amount)
	}
	hit(0, "Small", 60000)
	hit(1, "Another", 60000)
	if !s.Due.IsZero() || s.Skipped.Victim != "Another" {
		t.Fatal("combined separate rewards", s)
	}
	hit(2, "First", 146124)
	due := s.Due
	hit(10, "Low", 99999)
	hit(11, "low", 100001)
	s.observe(endTime.Add(12*time.Second), "Missing", delay, nil)
	if !s.Due.Equal(due) || s.Victim != "First" || len(s.pending.victims) != 1 || s.Skipped.Victim != "Missing" || *s.PvPFame != 146124 {
		t.Fatal("an ineligible kill interfered with a pending save", s)
	}
	hit(14, "Second", 100000)
	if !s.Due.Equal(endTime.Add(29*time.Second)) || s.Skipped != nil || strings.Join(s.pending.victims, ",") != "First,Second" {
		t.Fatal("eligible double kill lost", s)
	}
}

func TestPvPFameTestModeAndFilteredCard(t *testing.T) {
	s := captureSession{minPvPFame: 100000}
	gain := uint32(146124)
	s.observe(endTime, "Eligible", 0, &gain)
	if !s.Due.IsZero() || !strings.Contains(s.Result, "Test only") || s.PvPFame == nil || *s.PvPFame != gain {
		t.Fatal(s)
	}
	s.observe(endTime.Add(time.Second), "Unknown", 0, nil)
	if s.Skipped == nil || s.Skipped.Minimum != 100000 || s.Skipped.PvPFame != nil || !s.Due.IsZero() {
		t.Fatal(s)
	}

	s.focus(gameWindow())
	s.observe(endTime.Add(time.Minute), "High", 15*time.Second, &gain)
	s.requests = []fight{s.pending}
	c := &clip{recording: recording{Name: "fight.mp4", End: s.Due, Duration: time.Minute}}
	s.requests[0].deadline = c.End.Add(saveTimeout)
	if !s.verify(c.End, []*clip{c}) || len(c.DetectedVictims) != 1 || c.DetectedVictims[0] != "High" {
		t.Fatal("lost qualifying victim")
	}
	c.Kills = []replay.Kill{{Role: "Kill", Killer: "Me", Victim: "Low"}}
	if len(c.autoTargets("Me")) != 0 {
		t.Fatal("wrong victim's card accepted")
	}
	c.Kills[0].Victim = "High"
	if len(c.autoTargets("Me")) != 1 {
		t.Fatal("qualifying kill rejected")
	}
	c.DetectedVictims = nil
	c.Kills[0].Role = "Assist"
	if len(c.autoTargets("Me")) != 1 {
		t.Fatal("manual recordings affected")
	}
}
