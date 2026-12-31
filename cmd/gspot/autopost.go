package main

import (
	"strings"
	"time"

	"gspot/internal/replay"
)

// Remember the tick boxes when switched off. Each role starts at its own
// opt-in time, so adding assists cannot pick up older clips or delay kills.
type autoPostSettings struct {
	Kills, Assists bool
	KillsSince     time.Time `json:",omitzero"`
	AssistsSince   time.Time `json:",omitzero"`
}

func (p autoPostSettings) enabled() bool {
	return !p.KillsSince.IsZero() || !p.AssistsSince.IsZero()
}

func (p *autoPostSettings) disable() {
	p.KillsSince, p.AssistsSince = time.Time{}, time.Time{}
}

func (p autoPostSettings) allows(role string, saved time.Time) bool {
	switch role {
	case "Kill":
		return p.Kills && !p.KillsSince.IsZero() && saved.After(p.KillsSince)
	case "Assist":
		return p.Assists && !p.AssistsSince.IsZero() && saved.After(p.AssistsSince)
	}
	return false
}

func (a *app) setAutoPost(enabled, kills, assists bool, now time.Time) {
	since := func(selected bool, start time.Time) time.Time {
		if !enabled || !selected {
			return time.Time{}
		}
		if start.IsZero() {
			return now
		}
		return start
	}
	p := &a.AutoPost
	p.KillsSince = since(kills, p.KillsSince)
	p.AssistsSince = since(assists, p.AssistsSince)
	p.Kills, p.Assists = kills, assists
	for _, c := range a.Clips {
		if !c.autoPostStopped(*p) {
			continue
		}
		if c.ID == a.active && a.cancel != nil {
			// The worker still owns the file and upload session.
			a.cancel()
			continue
		}
		c.holdAutoPost()
	}
}

func (c *clip) waitForSecondCard() bool {
	if len(c.DetectedVictims) != 2 || len(c.Kills) != 1 {
		return false
	}
	k := c.Kills[0]
	return k.Role == "Kill" && (strings.EqualFold(k.Victim, c.DetectedVictims[0]) || strings.EqualFold(k.Victim, c.DetectedVictims[1]))
}

// Two events in the same MP4 alone do not identify a double kill. Both
// victims must match the deaths that triggered this particular save.
func (c *clip) autoTargets(player string) []replay.Kill {
	if len(c.Kills) == 1 {
		// A filtered save may also contain footage of a low-fame kill.
		// Only the qualifying victim's card can trigger an automatic post.
		k := c.Kills[0]
		if len(c.DetectedVictims) == 0 || (len(c.DetectedVictims) == 1 && k.Role == "Kill" &&
			strings.EqualFold(k.Killer, player) && strings.EqualFold(k.Victim, c.DetectedVictims[0])) {
			return c.Kills
		}
		return nil
	}
	if len(c.DetectedVictims) != 2 || len(c.Kills) != 2 {
		return nil
	}
	first, second := c.Kills[0], c.Kills[1]
	if first.ID == second.ID || first.Message == second.Message || strings.EqualFold(first.Victim, second.Victim) {
		return nil
	}
	// Discord returns newest first. Keep the two destinations in kill order.
	if strings.EqualFold(second.Victim, c.DetectedVictims[0]) {
		first, second = second, first
	}
	targets := []replay.Kill{first, second}
	for i, k := range targets {
		if k.Role != "Kill" || k.ID <= 0 || k.Message == "" ||
			!strings.EqualFold(k.Killer, player) || !strings.EqualFold(k.Victim, c.DetectedVictims[i]) {
			return nil
		}
	}
	return targets
}

// A competing recording for either card requires review, even if its own
// five-minute timer has not elapsed yet.
func (s *state) tryAutoPost(c *clip) {
	targets := c.autoTargets(s.Settings.Player)
	if len(targets) == 0 {
		return
	}
	for _, k := range targets {
		if !s.AutoPost.allows(k.Role, c.End) || k.MultipleCards {
			return
		}
		for _, other := range s.Clips {
			if other != c && (other.Phase == "waiting" || other.Phase == "choose") && k.InClip(other.End, other.Duration) {
				return
			}
		}
	}
	full := &cut{EndMS: c.Duration.Milliseconds()}
	if err := s.approve(c, targets, full, true); err != nil {
		c.Error = err.Error()
	}
}

func (c *clip) autoPostStopped(p autoPostSettings) bool {
	return c.Automatic && (c.Phase == "ready" || c.Phase == "retry") && !p.allows(c.Kills[0].Role, c.End)
}

func (c *clip) holdAutoPost() {
	c.Automatic = false
	c.RetryAt, c.Retries = time.Time{}, 0
	if c.Video != "" || c.Session != "" {
		// Preserve the exact upload for a manual retry. Recutting would
		// discard resumable work or upload an already posted video twice.
		c.Phase, c.Error = "failed", "Auto-post stopped. Check your video account before retrying manually."
		return
	}
	c.Phase, c.Cut, c.Error = "choose", nil, ""
}
