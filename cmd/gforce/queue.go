package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
	"golang.org/x/sys/windows"
)

const (
	settle = 10 * time.Minute
	expire = time.Hour
)

type recording struct {
	ID, Name     string
	End          time.Time
	Size         int64
	Duration     time.Duration
	Phase, Error string
	Kills        []replay.Kill
	Video        string
}

type clip struct {
	recording
	Session string
}

type state struct {
	Settings settings
	Google   youtube
	Live     bool
	Clips    []*clip
}

func (c *clip) open(folder string) (*os.File, error) {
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
		if slices.ContainsFunc(s.Clips, func(c *clip) bool { return c.Name == entry.Name() && c.End.Equal(end) }) {
			continue
		}
		f, err := openClip(filepath.Join(s.Settings.Folder, entry.Name()))
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			continue
		}
		if err != nil {
			return changed, err
		}
		duration, err := replay.Duration(f, info.Size())
		f.Close()
		c := &clip{recording: recording{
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

func (s *state) earliest(now time.Time) time.Time {
	var from time.Time
	for _, c := range s.Clips {
		if c.Phase == "waiting" && now.Sub(c.End) >= settle {
			start := c.End.Add(-c.Duration)
			if from.IsZero() || start.Before(from) {
				from = start
			}
		}
	}
	return from
}

func (s *state) claimed(id int64) bool {
	for _, c := range s.Clips {
		switch c.Phase {
		case "shared", "ready", "failed":
			if c.Kills[0].ID == id {
				return true
			}
		}
	}
	return false
}

func (s *state) match(now time.Time, kills []replay.Kill) bool {
	changed := false
	for _, c := range s.Clips {
		if c.Phase != "waiting" || now.Sub(c.End) < settle {
			continue
		}
		duplicate := false
		for _, k := range kills {
			if !k.InClip(c.End, c.Duration) {
				continue
			}
			if s.claimed(k.ID) {
				duplicate = true
				continue
			}
			c.Kills = append(c.Kills, k)
		}
		switch {
		case len(c.Kills) == 0 && duplicate:
			c.Phase = "duplicate"
		case len(c.Kills) == 0 && now.Sub(c.End) < expire:
			continue
		case len(c.Kills) == 0:
			c.Phase = "missed"
		case !s.Live:
			c.Phase = "preview"
		case len(c.Kills) > 1 || duplicate || slices.ContainsFunc(s.Clips, func(other *clip) bool {
			return c != other && (other.Phase == "waiting" || other.Phase == "choose") &&
				c.Kills[0].InClip(other.End, other.Duration)
		}):
			c.Phase = "choose"
		default:
			c.Phase = "ready"
		}
		changed = true
	}
	return changed
}

func (s *state) choose(id string, event int64) error {
	for _, c := range s.Clips {
		if c.ID != id {
			continue
		}
		if event == 0 && (c.Phase == "waiting" || c.Phase == "choose" || c.Phase == "failed") {
			c.Phase, c.Error = "skipped", ""
			return nil
		}
		if !s.Live {
			return errors.New("sharing is off")
		}
		if c.Phase == "failed" && c.Kills[0].ID == event {
			c.Phase, c.Error = "ready", ""
			return nil
		}
		if c.Phase != "choose" || s.claimed(event) {
			break
		}
		for _, k := range c.Kills {
			if k.ID == event {
				c.Kills, c.Phase = []replay.Kill{k}, "ready"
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
