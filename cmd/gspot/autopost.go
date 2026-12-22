package main

import "time"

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

// One recording, one event. Leave competing recordings for the player,
// including a later recording whose five-minute timer has not elapsed.
func (s *state) tryAutoPost(c *clip) {
	k := c.Kills[0]
	if !s.AutoPost.allows(k.Role, c.End) {
		return
	}
	for _, other := range s.Clips {
		if other != c && (other.Phase == "waiting" || other.Phase == "choose") && k.InClip(other.End, other.Duration) {
			return
		}
	}
	full := &cut{EndMS: c.Duration.Milliseconds()}
	if err := s.choose(c.ID, k.ID, full, k.Title); err != nil {
		c.Error = err.Error()
		return
	}
	c.Automatic = true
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
