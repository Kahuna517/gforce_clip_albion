package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"gspot/internal/replay"
)

const (
	detectOnly             = "test"
	autoSave               = "auto"
	defaultPostKillSeconds = 15
	maxPostKillSeconds     = 30
	doubleKillWindow       = 20 * time.Second
	fightLead              = 15 * time.Second
	saveGrace              = 10 * time.Second
	saveTimeout            = 30 * time.Second
)

// Zero means the installation has never set a delay.
func (s *state) postKillDelay() time.Duration {
	seconds := s.PostKillSeconds
	if seconds == 0 {
		seconds = defaultPostKillSeconds
	}
	return time.Duration(seconds) * time.Second
}

// Adjacent NVIDIA saves may only contain footage since the previous save.
// Use the latest recording that started independently to estimate the buffer.
func (s *state) replayLength() time.Duration {
	for i := len(s.Clips) - 1; i >= 0; i-- {
		c := s.Clips[i]
		if c.Duration <= 0 {
			continue
		}
		if i > 0 {
			prev := s.Clips[i-1]
			start := c.End.Add(-c.Duration)
			if prev.Duration > 0 && start.Sub(prev.End).Abs() < time.Second {
				continue
			}
		}
		return c.Duration.Truncate(time.Second)
	}
	return 0
}

func doubleKillWait(length time.Duration) time.Duration {
	if length == 0 {
		return doubleKillWindow
	}
	return min(doubleKillWindow, max(0, length-fightLead))
}

type captureStatus struct {
	Listening, Watching, Linked bool
	LastRead, Last, Due         time.Time `json:",omitzero"`
	Victim, Result, Warning     string
	PvPFame                     *uint32      `json:",omitempty"`
	Skipped                     *skippedKill `json:",omitempty"`
}

// Keep a rejected kill separate from the fight NVIDIA is still saving.
type skippedKill struct {
	At      time.Time
	Victim  string
	PvPFame *uint32
	Minimum uint32
}

type fight struct {
	first, last, deadline time.Time
	delay, replayLength   time.Duration
	victims               []string
	fameFiltered          bool
}

func (f fight) saveAt() time.Time {
	if len(f.victims) == 1 {
		return f.first.Add(max(f.delay, doubleKillWait(f.replayLength)))
	}
	// Restart the loot timer on each distinct kill. Keep the start of the
	// fight in the buffer even when a longer chain keeps extending it.
	limit := doubleKillWindow + f.delay
	if f.replayLength > 0 {
		limit = max(f.delay, f.replayLength-fightLead)
	}
	return f.first.Add(min(f.last.Sub(f.first)+f.delay, limit))
}

// Keep the game connection (and its zone identity) across mode changes.
// Only the pending NVIDIA work is tied to an Auto-save session.
type saveMode struct {
	ctx    context.Context
	cancel context.CancelFunc
	since  time.Time
}

func (a *app) stopSaving() {
	if a.saving != nil {
		a.saving.cancel()
		a.saving = nil
	}
}

func (f fight) coveredBy(end time.Time, duration time.Duration) bool {
	return duration > 0 && !end.Before(f.last) && !end.Add(-duration).After(f.first)
}

type captureSession struct {
	captureStatus
	window       windows.HWND
	replayLength time.Duration
	minPvPFame   uint32
	recent       map[string]time.Time
	pending      fight
	requests     []fight
}

// A failed startup check leaves capture off until the player enables it again.
func (a *app) restoreCapture() (changed bool) {
	if err := a.setCapture(context.Background(), a.CaptureMode); err != nil {
		a.disableCapture()
		a.capture.Warning = "Capture could not start. " + err.Error()
		return true
	}
	return false
}

// Delayed requests never carry over to another folder or a new session.
func (a *app) disableCapture() {
	a.stopSaving()
	if a.stopCapture != nil {
		a.stopCapture()
		a.stopCapture = nil
	}
	a.CaptureMode, a.capture = "", captureStatus{}
}

// Check prerequisites before replacing the current (possibly Test) session.
func (a *app) setCapture(ctx context.Context, mode string) error {
	if mode == "" {
		a.disableCapture()
		return nil
	}
	if mode != detectOnly && mode != autoSave {
		return errors.New("choose Off, Test or Auto-save kills")
	}
	if a.Settings.Folder == "" {
		return errors.New("set up the Albion replay folder first")
	}
	if strings.TrimSpace(a.Settings.Player) == "" || strings.ContainsAny(a.Settings.Player, "\r\n") {
		return errors.New("set your Albion character in settings first")
	}
	if folder, err := os.Stat(a.Settings.Folder); err != nil || !folder.IsDir() {
		return errors.New("the Albion replay folder is unavailable. Check the folder in settings")
	}
	if mode == autoSave {
		if err := checkReplay(ctx); err != nil {
			return err
		}
	}
	if a.stopCapture == nil {
		if err := a.startMonitoring(ctx); err != nil {
			return err
		}
	}
	a.stopSaving()
	if mode == autoSave {
		request, cancel := context.WithCancel(context.Background())
		a.saving = &saveMode{request, cancel, time.Now()}
	}
	a.CaptureMode = mode
	return nil
}

func (a *app) startMonitoring(ctx context.Context) error {
	session, cancel := context.WithCancel(context.Background())
	events, err := a.openPackets(session, a.Settings.Player)
	if err != nil {
		cancel()
		return err
	}
	select {
	case e := <-events:
		if e.Type != "ready" {
			cancel()
			return e.failure()
		}
		a.capture = captureStatus{Listening: e.Listening}
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	case <-time.After(5 * time.Second):
		cancel()
		return errors.New("Albion packet reader did not start within 5 seconds. Check Npcap")
	}
	a.stopCapture = cancel
	go a.watchKills(session, a.Settings.Folder, events, a.capture)
	return nil
}

func (s *captureSession) focus(hwnd windows.HWND) {
	if hwnd == s.window {
		return
	}
	if !s.Due.IsZero() {
		s.Result = ""
		s.Warning = "Save cancelled because you left Albion. Use your replay shortcut if needed."
		s.Due, s.pending = time.Time{}, fight{}
	}
	s.window, s.Watching = hwnd, hwnd != 0
}

func (s *captureSession) observe(at time.Time, name string, delay time.Duration, fame *uint32) {
	// A retransmitted death or a second adapter can report the same kill.
	if name == "" || at.Before(s.Last) || (s.Skipped != nil && at.Before(s.Skipped.At)) {
		return
	}
	if s.recent == nil {
		s.recent = make(map[string]time.Time)
	}
	for victim, seen := range s.recent {
		if at.Sub(seen) >= 15*time.Second && (s.Due.IsZero() || seen.Before(s.pending.first)) {
			delete(s.recent, victim)
		}
	}
	key := strings.ToLower(name)
	if _, ok := s.recent[key]; ok {
		return
	}
	s.recent[key] = at
	// Each kill must qualify by itself. A smaller or unconfirmed reward must
	// neither start a save nor restart the timer for a previous kill.
	if s.minPvPFame > 0 && (fame == nil || *fame < s.minPvPFame) {
		s.Skipped = &skippedKill{At: at, Victim: name, PvPFame: fame, Minimum: s.minPvPFame}
		return
	}
	s.PvPFame, s.Skipped = fame, nil
	s.Last, s.Victim, s.Warning, s.Result = at, name, "", ""
	if delay == 0 {
		s.Result = "Test only. No replay requested."
		return
	}
	if s.window == 0 {
		s.Warning = "Kill detected while Albion was in the background. No replay requested."
		return
	}
	if s.Due.IsZero() {
		// Moving the slider affects the next fight, never a running timer.
		s.pending = fight{first: at, delay: delay, replayLength: s.replayLength, fameFiltered: s.minPvPFame > 0}
	}
	s.pending.last = at
	s.pending.victims = append(s.pending.victims, name)
	s.Due = s.pending.saveAt()
	s.Result = "Keep Albion in front until the save."
}

// The folder scanner deliberately waits for files to settle. Check for a
// manual save here too, before asking NVIDIA for another copy of the fight.
func recordingStarted(folder string, fightToSave fight, now time.Time) (bool, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mp4") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return false, err
		}
		end := info.ModTime()
		if end.Before(fightToSave.last) || end.After(now) {
			continue
		}
		file, err := openClip(filepath.Join(folder, entry.Name()))
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			// NVIDIA is still writing. Wait for the normal watcher to confirm.
			return true, nil
		}
		if err != nil {
			return false, err
		}
		duration, err := replay.Duration(file, info.Size())
		file.Close()
		if err == nil && fightToSave.coveredBy(end, duration) {
			return true, nil
		}
	}
	return false, nil
}

func (s *captureSession) request(ctx context.Context, folder string, now time.Time, foreground func() windows.HWND) error {
	if s.Due.IsZero() || now.Before(s.Due) {
		return nil
	}
	f, due := s.pending, s.Due
	s.Due, s.pending = time.Time{}, fight{}
	if err := ctx.Err(); err != nil {
		return err
	}
	if now.Sub(due) > saveGrace {
		return errors.New("missed the replay window. Use your shortcut if the fight is still buffered")
	}
	exists, err := recordingStarted(folder, f, now)
	if err != nil {
		return err
	}
	if !exists {
		if err := checkReplay(ctx); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.window == 0 || foreground() != s.window {
			return errors.New("save cancelled because Albion lost focus")
		}
		if err := saveReplay(ctx); err != nil {
			return err
		}
	}
	f.deadline = now.Add(saveTimeout)
	s.requests = append(s.requests, f)
	s.Result = "Checking the replay folder for a new MP4."
	return nil
}

// A successful overlay response is not proof of a save. Only acknowledge
// a completed MP4 that the normal watcher can read and that spans the fight.
func (s *captureSession) verify(now time.Time, clips []*clip) (changed bool) {
	waiting := s.requests[:0]
	for _, f := range s.requests {
		name := ""
		for i := len(clips) - 1; i >= 0; i-- {
			c := clips[i]
			if !c.End.After(f.deadline) && f.coveredBy(c.End, c.Duration) {
				name = c.Name
				// Keep the suggested cut tied to the delay used for this replay.
				c.PostKillSeconds = int(f.delay / time.Second)
				if len(f.victims) > 1 || f.fameFiltered {
					c.DetectedVictims = f.victims
				}
				changed = true
				break
			}
		}
		if name == "" && now.Before(f.deadline) {
			waiting = append(waiting, f)
		} else if name == "" {
			s.Warning = "No completed replay covered the kill within 30 seconds. Check Instant Replay and the Albion recording folder."
			if f.last.Equal(s.Last) {
				s.Result = ""
			}
		} else if f.last.Equal(s.Last) {
			s.Result = "Replay found · " + name
		}
	}
	s.requests = waiting
	return changed
}

func (s *captureSession) receive(event packetEvent, now time.Time, delay time.Duration) error {
	switch event.Type {
	case "identity":
		s.Linked = event.Linked
	case "sockets":
		s.Listening, s.LastRead = event.Listening, time.Time{}
		if !s.Listening {
			s.Linked = false
			s.focus(0)
		}
	case "traffic", "kill":
		at := time.UnixMilli(event.At)
		if now.Sub(at) > 3*time.Second || at.After(now.Add(time.Second)) {
			if event.Type == "kill" {
				s.Warning = "A delayed kill notification was skipped. Use your shortcut if the fight is still buffered."
			}
			return nil
		}
		s.LastRead = at
		if event.Type == "kill" {
			s.observe(at, event.Victim, delay, event.PvPFame)
		}
	default:
		return event.failure()
	}
	return nil
}

func (a *app) watchKills(ctx context.Context, folder string, events <-chan packetEvent, initial captureStatus) {
	s := captureSession{captureStatus: initial}
	var previous *saveMode
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		var event packetEvent
		var received bool
		select {
		case <-ctx.Done():
			return
		case event = <-events:
			received = true
		case <-ticker.C:
		}
		a.mu.Lock()
		mode := a.saving
		s.minPvPFame = a.MinPvPFame
		var delay time.Duration
		if mode != nil && event.Type == "kill" && event.At >= mode.since.UnixMilli() {
			delay = a.postKillDelay()
			s.replayLength = a.replayLength()
		}
		a.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if mode != previous {
			previous = mode
			if !s.Due.IsZero() {
				s.pending, s.Due = fight{}, time.Time{}
				s.Result = "Save cancelled after changing mode."
			}
		}
		if mode != nil && s.Listening {
			s.focus(foregroundAlbion())
		}
		if received {
			if err := s.receive(event, time.Now(), delay); err != nil {
				a.mu.Lock()
				if ctx.Err() == nil {
					a.disableCapture()
					a.capture.Warning = err.Error()
					a.persist()
				}
				a.mu.Unlock()
				return
			}
		}
		if mode != nil {
			if err := s.request(mode.ctx, folder, time.Now(), foregroundAlbion); err != nil && mode.ctx.Err() == nil {
				s.Warning, s.Result = err.Error(), ""
			}
		}
		a.mu.Lock()
		if ctx.Err() != nil {
			a.mu.Unlock()
			return
		}
		if s.verify(time.Now(), a.Clips) {
			a.persist()
		}
		a.capture = s.captureStatus
		a.mu.Unlock()
	}
}
