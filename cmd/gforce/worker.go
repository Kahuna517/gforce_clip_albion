package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sync"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
)

type app struct {
	mu sync.Mutex
	state
	saveState            func(*state) error
	login                login
	connection, trimDir  string
	since, nextPoll      time.Time
	polling              bool
	cache                map[int64]replay.Event
	scanError, pollError string
	active               string
	progress             int
	cancel               context.CancelFunc
}

func (a *app) persist() {
	if err := a.saveState(&a.state); err != nil {
		log.Fatalf("Stopped because the replay queue could not be saved: %v", err)
	}
}

func (a *app) setMode(live bool, now time.Time) {
	if a.cancel != nil {
		a.cancel()
	}
	for _, c := range a.Clips {
		switch c.Phase {
		case "waiting", "choose", "ready", "retry", "failed":
			c.Phase, c.Error, c.RetryAt = "skipped", "", time.Time{}
		}
	}
	a.clearSkipped()
	a.Live, a.since = live, now
	a.nextPoll = time.Time{}
	a.scanError, a.pollError = "", ""
}

func (a *app) canSwitch() bool {
	if a.active != "" {
		return false
	}
	for _, c := range a.Clips {
		if c.Video == "" && (c.Phase == "ready" || c.Phase == "retry") {
			return false
		}
	}
	return true
}

// An old auto-share job has no approved cut. A different Google sign-in
// must never inherit an approval or a resumable upload from the old one.
func (a *app) restoreReviews(switched bool) bool {
	changed := false
	for _, c := range a.Clips {
		pending := c.Phase == "ready" || c.Phase == "retry" || c.Phase == "failed"
		if c.Video != "" || (!pending && c.Phase != "choose" && c.Phase != "preview") {
			continue
		}
		// Recordings matched before the title editor only have the two names.
		for i := range c.Kills {
			k := &c.Kills[i]
			if k.Title == "" {
				k.Title = suggestedTitle(*k)
				changed = true
			}
		}
		if !pending || (!switched && c.validCut(c.Cut)) {
			continue
		}
		c.Phase, c.Error, c.RetryAt, c.Retries = "choose", "", time.Time{}, 0
		if c.Session != "" {
			c.Error = "Check YouTube Studio for a previous upload before sharing this clip again."
		}
		a.discardUpload(c)
		changed = true
	}
	return changed
}

func (a *app) clearSkipped() {
	for _, c := range a.Clips {
		if c.Phase == "skipped" && c.ID != a.active && c.Session != "" {
			a.discardUpload(c)
		}
	}
}

func (a *app) scan(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Settings.Folder == "" {
		return
	}
	changed, err := a.state.scan(a.since, now)
	a.scanError = ""
	if err != nil {
		a.scanError = err.Error()
	}
	if changed {
		a.persist()
	}
}

func (a *app) updateSearch(now time.Time) time.Time {
	from, expired := a.pollWindow(now)
	if expired {
		a.persist()
	}
	if from.IsZero() {
		a.pollError = ""
	}
	return from
}

func (a *app) poll(ctx context.Context, now time.Time) {
	a.mu.Lock()
	from := a.updateSearch(now)
	if from.IsZero() || a.polling || now.Before(a.nextPoll) || a.scanError != "" {
		a.mu.Unlock()
		return
	}
	s, since := a.Settings, a.since
	a.polling = true
	a.nextPoll = now.Add(time.Minute)
	a.mu.Unlock()

	started := time.Now()
	kills, err := s.kills(ctx, from, a.cache)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.polling = false
	if !a.since.Equal(since) || a.scanError != "" || ctx.Err() != nil {
		return
	}
	// Expire searches at receipt, but only match clips that were due at request time.
	received := now.Add(time.Since(started))
	if a.updateSearch(received).IsZero() {
		return
	}
	if err != nil {
		a.pollError = err.Error()
		if temporary, ok := errors.AsType[*temporaryError](err); ok && received.Add(temporary.after).After(a.nextPoll) {
			a.nextPoll = received.Add(temporary.after)
		}
		return
	}
	a.pollError = ""
	if a.match(now, kills) {
		a.persist()
	}
}

func (a *app) run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var jobs sync.WaitGroup
	defer jobs.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			a.scan(now)
			// Keep scanning while a lookup or upload is in progress.
			jobs.Go(func() { a.poll(ctx, now) })
			jobs.Go(func() { a.publishNext(ctx) })
		}
	}
}

func (a *app) publishNext(ctx context.Context) {
	a.mu.Lock()
	var c *clip
	if a.Live && a.cancel == nil && ctx.Err() == nil {
		for _, item := range a.Clips {
			if item.Phase == "ready" || item.Phase == "retry" && !time.Now().Before(item.RetryAt) {
				c = item
				break
			}
		}
	}
	if c == nil {
		a.mu.Unlock()
		return
	}
	cfg, google := a.Settings, a.Google
	publishCtx, cancel := context.WithCancel(ctx)
	c.Phase, c.Error, c.RetryAt = "ready", "", time.Time{}
	a.active, a.cancel, a.progress = c.ID, cancel, 0
	a.mu.Unlock()

	err := a.publish(publishCtx, cfg, google, c)
	cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active, a.cancel = "", nil
	if c.Phase == "skipped" {
		a.discardUpload(c)
	} else if err == nil {
		c.Phase = "shared"
	} else if c.Phase == "ready" && ctx.Err() == nil {
		c.publicationFailed(err, time.Now())
		if c.Session == "" {
			a.discardUpload(c)
		}
	}
	a.persist()
}

func (c *clip) publicationFailed(err error, now time.Time) {
	c.Phase, c.Error = "failed", err.Error()
	if errors.Is(err, errUploadExpired) || errors.Is(err, errLostCut) {
		c.Session = ""
		return
	}
	delays := [...]time.Duration{15 * time.Second, 30 * time.Second, time.Minute}
	temporary, ok := errors.AsType[*temporaryError](err)
	if !ok || c.Retries >= len(delays) {
		return
	}
	delay := max(delays[c.Retries], temporary.after)
	c.Retries++
	c.Phase, c.RetryAt = "retry", now.Add(delay)
}

func (a *app) publish(ctx context.Context, cfg settings, google youtube, c *clip) error {
	k := c.Kills[0]
	if c.Video != "" {
		posts, err := cfg.botMessages(ctx, k.Time)
		if err != nil {
			return err
		}
		for _, m := range posts {
			if m.Reference.ID == k.Message && m.Content == "https://youtu.be/"+c.Video {
				return nil
			}
		}
	} else {
		if err := cfg.verify(ctx, k); err != nil {
			return err
		}
		video, err := a.uploadClip(ctx, cfg, google, c)
		if err != nil {
			return err
		}
		a.mu.Lock()
		c.Video = video
		a.discardUpload(c)
		a.persist()
		a.mu.Unlock()
	}
	if err := cfg.verify(ctx, k); err != nil {
		return err
	}
	return cfg.reply(ctx, k, c.Video)
}

func (a *app) uploadClip(ctx context.Context, cfg settings, google youtube, c *clip) (string, error) {
	if !c.validCut(c.Cut) {
		return "", errors.New("review the recording before uploading")
	}
	source, err := c.open(cfg.Folder)
	if err != nil {
		return "", err
	}
	defer source.Close()
	file, size, hash := source, c.Size, ""
	if c.trimmed() {
		a.mu.Lock()
		a.progress = -1
		a.mu.Unlock()
		file, size, hash, err = a.openTrim(ctx, source, c)
		if err != nil {
			return "", err
		}
		defer file.Close()
		a.mu.Lock()
		a.progress = 0
		a.mu.Unlock()
	}
	t, err := google.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {google.Refresh}})
	if err != nil {
		return "", err
	}
	resume := c.Session != ""
	if !resume {
		session, err := startUpload(ctx, t.Access, c.Kills[0], size)
		if err != nil {
			return "", fmt.Errorf("start upload: %w", err)
		}
		a.mu.Lock()
		c.Session, c.UploadHash = session, hash
		a.persist()
		a.mu.Unlock()
	}
	return upload(ctx, c.Session, t.Access, file, size, resume, func(n int64) {
		a.mu.Lock()
		a.progress = int(n * 100 / size)
		a.mu.Unlock()
	})
}
