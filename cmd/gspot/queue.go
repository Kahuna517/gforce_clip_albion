package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"gspot/internal/replay"
)

const (
	settle = 5 * time.Minute
	expire = time.Hour
)

type recording struct {
	ID, Name        string
	End             time.Time
	Size            int64
	Duration        time.Duration
	Phase, Error    string
	Kills           []replay.Kill
	PostKillSeconds int  `json:",omitempty"`
	PostAsThread    bool `json:",omitempty"`
	Automatic       bool `json:",omitempty"`
	Cut             *cut `json:",omitempty"`
	Video           string
	SecondVideo     string    `json:",omitempty"`
	RetryAt         time.Time `json:",omitzero"`
}

type clip struct {
	recording
	nextCheck       time.Time
	Original        fileIdentity `json:",omitzero"`
	Session         string
	Split           *cloudSplit `json:",omitempty"`
	UploadHash      string      `json:",omitempty"`
	Retries         int         `json:",omitempty"`
	DetectedVictims []string    `json:",omitempty"`
	// Keep the first card's existing PlayerMessage field across upgrades.
	cardDelivery
	SecondCard cardDelivery `json:",omitzero"`
}

type cardDelivery struct {
	Delivered     bool      `json:",omitempty"`
	PlayerMessage string    `json:",omitempty"`
	PlayerPosted  time.Time `json:",omitzero"`
}

// Keep only what the folder watcher and duplicate-post check still need.
type removedReplay struct {
	Name        string
	End         time.Time
	SharedEvent int64 `json:",omitempty"`
	SecondEvent int64 `json:",omitempty"`
}

// Offsets are relative to the original recording. Matching always uses its
// original duration and timestamp, even when only a few seconds are shared.
type cut struct {
	StartMS, EndMS int64
}

func (r *recording) validCut(part *cut) bool {
	return part != nil && part.StartMS >= 0 && part.StartMS < part.EndMS && part.EndMS <= r.Duration.Milliseconds()
}

func (r *recording) trimmed() bool {
	return r.Cut != nil && (r.Cut.StartMS != 0 || r.Cut.EndMS != r.Duration.Milliseconds())
}

type state struct {
	Settings      settings
	Google        youtube
	Cloud         cloudinaryKeys
	UseCloudinary bool
	Live          bool
	Clips         []*clip
	Removed       []removedReplay `json:",omitempty"`
	// A choice made for the old screen reader does not opt into Npcap.
	CaptureMode     string `json:"PacketCaptureMode,omitempty"`
	PostKillSeconds int    `json:",omitempty"`
	MinPvPFame      uint32 `json:",omitempty"`
	PreferThread    bool   `json:",omitempty"`
	AutoPost        autoPostSettings
	Language        string
}

func (c *recording) validName() bool {
	return filepath.IsLocal(c.Name) && !strings.ContainsAny(c.Name, `\/:`) && strings.EqualFold(filepath.Ext(c.Name), ".mp4")
}

func (c *recording) open(folder string) (*os.File, error) {
	if !c.validName() {
		return nil, errors.New("invalid recording name")
	}
	f, err := openClip(filepath.Join(folder, c.Name))
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (info.Size() != c.Size || !info.ModTime().Equal(c.End)) {
		err = errors.New("recording changed since matching")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (s *state) scan(since, now time.Time) (bool, error) {
	entries, err := os.ReadDir(s.Settings.Folder)
	if err != nil {
		return false, err
	}
	changed := false
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mp4") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return changed, err
		}
		end := info.ModTime().UTC()
		if !end.After(since) || now.Sub(end) < 5*time.Second {
			continue
		}
		if slices.ContainsFunc(s.Clips, func(c *clip) bool { return c.Name == entry.Name() && c.End.Equal(end) }) ||
			slices.ContainsFunc(s.Removed, func(c removedReplay) bool { return c.Name == entry.Name() && c.End.Equal(end) }) {
			continue
		}
		f, err := openClip(filepath.Join(s.Settings.Folder, entry.Name()))
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			continue
		}
		if err != nil {
			return changed, err
		}
		original, err := identifyFile(f)
		if err != nil {
			f.Close()
			return changed, err
		}
		duration, err := replay.Duration(f, info.Size())
		f.Close()
		c := &clip{Original: original, recording: recording{
			ID: rand.Text(), Name: entry.Name(), Size: info.Size(), Duration: duration, End: end, Phase: "waiting",
		}}
		if err != nil {
			c.Phase, c.Error = "invalid", err.Error()
		}
		s.Clips = append(s.Clips, c)
		changed = true
	}
	return changed, nil
}

func (c *clip) dueForMatch(now time.Time) bool {
	return c.Phase == "waiting" && now.Sub(c.End) >= settle && !now.Before(c.nextCheck)
}

// End the search even when Discord or Albion is unavailable.
func (s *state) pollWindow(now time.Time) (from time.Time, expired bool) {
	for _, c := range s.Clips {
		if c.Phase == "waiting" && now.Sub(c.End) >= expire {
			c.Phase, expired = "missed", true
			// A second card may never pass the channel's loot filter.
			// Leave the one available match for manual review.
			if len(c.Kills) == 1 {
				c.Phase = "preview"
				if s.claimed(c.Kills[0].ID) {
					c.Phase = "duplicate"
				} else if s.Live {
					c.Phase = "choose"
				}
			}
		}
		if !c.dueForMatch(now) {
			continue
		}
		start := c.End.Add(-c.Duration)
		if from.IsZero() || start.Before(from) {
			from = start
		}
	}
	return from, expired
}

func (s *state) claimed(id int64) bool {
	for _, removed := range s.Removed {
		if id != 0 && (removed.SharedEvent == id || removed.SecondEvent == id) {
			return true
		}
	}
	for _, c := range s.Clips {
		if c.Video != "" || c.Phase == "shared" || c.Phase == "ready" || c.Phase == "retry" || c.Phase == "failed" {
			if slices.ContainsFunc(c.Kills, func(k replay.Kill) bool { return k.ID == id }) {
				return true
			}
		}
	}
	return false
}

// The worker and scanner use the same lock as this action. A stale dialog
// must not discard a clip that started uploading or changed state.
func (a *app) removeClip(id, phase string, deleteVideo bool) error {
	for i, c := range a.Clips {
		if c.ID != id {
			continue
		}
		if id == a.active || c.Phase != phase {
			return errRemoveChanged
		}
		if deleteVideo {
			if err := c.deleteOriginal(a.Settings.Folder); err != nil {
				return err
			}
		}
		removed := removedReplay{Name: c.Name, End: c.End}
		if (c.Phase == "shared" || c.Video != "") && len(c.Kills) > 0 {
			removed.SharedEvent = c.Kills[0].ID
			if len(c.Kills) == 2 {
				removed.SecondEvent = c.Kills[1].ID
			}
		}
		a.discardUpload(c)
		a.Removed = append(a.Removed, removed)
		a.Clips = slices.Delete(a.Clips, i, i+1)
		return nil
	}
	return errRemoveChanged
}

func (s *state) match(now time.Time, kills []replay.Kill) bool {
	changed := false
	for _, c := range s.Clips {
		if !c.dueForMatch(now) {
			continue
		}
		previous := c.Kills
		c.Kills = nil
		duplicate := false
		for _, k := range kills {
			if !k.InClip(c.End, c.Duration) {
				continue
			}
			if s.claimed(k.ID) {
				duplicate = true
				continue
			}
			k.Title = suggestedTitle(k)
			c.Kills = append(c.Kills, k)
		}
		switch {
		case len(c.Kills) == 0 && duplicate:
			c.Phase = "duplicate"
		case len(c.Kills) == 0 || (!duplicate && c.waitForSecondCard()):
			// A late post must not delay the first check of another replay.
			c.nextCheck = now.Add(time.Minute)
			changed = changed || !slices.Equal(previous, c.Kills)
			continue
		case !s.Live:
			c.Phase = "preview"
		default:
			c.Phase = "choose"
			if !duplicate {
				s.tryAutoPost(c)
			}
		}
		changed = true
	}
	return changed
}

// A manual choice approves a single destination. A verified double kill
// keeps both cards with one full recording and one upload session.
func (s *state) approve(c *clip, targets []replay.Kill, part *cut, automatic bool) error {
	if !c.validCut(part) {
		return errors.New("select a start and end inside this recording")
	}
	if err := checkTitle(uploadTitle(targets)); err != nil {
		return err
	}
	if s.UseCloudinary && c.Size > 2*cloudLimit && part.StartMS == 0 && part.EndMS == c.Duration.Milliseconds() {
		return errCloudSize
	}
	c.Cut, c.Error, c.Automatic = part, "", automatic
	c.PostAsThread = s.PreferThread
	c.Kills, c.Phase = targets, "ready"
	return nil
}

func (s *state) choose(id string, event int64, part *cut, title string) error {
	for _, c := range s.Clips {
		if c.ID != id {
			continue
		}
		if event == 0 && (c.Phase == "waiting" || c.Phase == "choose" || c.Phase == "retry" || c.Phase == "failed") {
			c.Phase, c.Error, c.RetryAt = "skipped", "", time.Time{}
			return nil
		}
		if !s.Live {
			return errors.New("sharing is off")
		}
		if c.Phase == "failed" && c.Kills[0].ID == event && part == nil {
			if c.Video == "" && !c.validCut(c.Cut) {
				return errors.New("review the recording before uploading")
			}
			c.Phase, c.Error, c.Retries, c.Automatic = "ready", "", 0, false
			return nil
		}
		if c.Phase != "choose" || s.claimed(event) {
			break
		}
		for _, k := range c.Kills {
			if k.ID == event {
				k.Title = strings.TrimSpace(title)
				if err := s.approve(c, []replay.Kill{k}, part, false); err != nil {
					return err
				}
				for _, other := range s.Clips {
					if other.Phase == "choose" {
						other.Kills = slices.DeleteFunc(other.Kills, func(k replay.Kill) bool { return k.ID == event })
						if len(other.Kills) == 0 {
							other.Phase = "duplicate"
						}
					}
				}
				return nil
			}
		}
	}
	return errors.New("this selection is no longer available")
}
