package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"gspot/internal/replay"
	"gspot/internal/update"
)

type app struct {
	mu sync.Mutex
	state
	updates              *update.Client
	saveState            func(*state) error
	login                login
	connection, trimDir  string
	since, pollRetryAt   time.Time
	polling              bool
	cache                map[int64]replay.Event
	scanError, pollError string
	active               string
	progress             int
	cancel               context.CancelFunc
	capture              captureStatus
	openPackets          func(context.Context, string) (<-chan packetEvent, error)
	stopCapture          context.CancelFunc
	saving               *saveMode
}

func (a *app) persist() {
	if err := a.saveState(&a.state); err != nil {
		fatalError(fmt.Errorf("GSpot stopped because the replay queue could not be saved: %w", err))
	}
}

func (a *app) setMode(live bool, now time.Time) {
	a.AutoPost.disable()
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
	a.pollRetryAt = time.Time{}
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

// An old auto-share job has no approved cut. A different video account
// must never inherit an approval or a resumable upload from the old one.
func (a *app) restoreReviews(switched bool) bool {
	changed := false
	if (switched || !a.Live) && a.AutoPost.enabled() {
		a.AutoPost.disable()
		changed = true
	}
	for _, c := range a.Clips {
		if c.autoPostStopped(a.AutoPost) {
			c.holdAutoPost()
			changed = true
		}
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
		if strings.HasPrefix(c.Session, "replay_") {
			c.Error = "Check the Cloudinary Media Library for a previous upload before sharing this clip again."
		} else if c.Session != "" {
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
	if from.IsZero() || a.polling || now.Before(a.pollRetryAt) || a.scanError != "" {
		a.mu.Unlock()
		return
	}
	s, since := a.Settings, a.since
	a.polling = true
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
		// Service errors and rate limits apply to the entire channel.
		a.pollRetryAt = now.Add(time.Minute)
		if temporary, ok := errors.AsType[*temporaryError](err); ok && received.Add(temporary.after).After(a.pollRetryAt) {
			a.pollRetryAt = received.Add(temporary.after)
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
	cfg := a.Settings
	publishCtx, cancel := context.WithCancel(ctx)
	c.Phase, c.Error, c.RetryAt = "ready", "", time.Time{}
	a.active, a.cancel, a.progress = c.ID, cancel, 0
	a.mu.Unlock()

	err := a.publish(publishCtx, cfg, c)
	cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active, a.cancel = "", nil
	if c.Phase == "skipped" {
		a.discardUpload(c)
	} else if err == nil {
		c.Phase, c.PlayerMessage = "shared", ""
	} else if c.autoPostStopped(a.AutoPost) {
		c.holdAutoPost()
	} else if errors.Is(err, errCloudSize) {
		a.discardUpload(c)
		c.Phase, c.Error, c.Automatic, c.Retries = "choose", err.Error(), false, 0
	} else if errors.Is(err, errThreadTaken) && c.Video == "" && c.Session == "" {
		// No upload began. Let the player explicitly choose a normal reply.
		c.Phase, c.Error, c.Automatic = "choose", err.Error(), false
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
	if pending, ok := errors.AsType[*pendingPlayer](err); ok {
		if c.PlayerMessage == "" {
			c.PlayerMessage = pending.id
			c.Phase, c.RetryAt, c.Retries = "retry", pending.posted.Add(playerRefreshAge), 0
			c.Error = pending.Error()
			return
		}
		// An edit was already attempted. Only check for its result on retries.
		err = &temporaryError{error: err}
	}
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

func (a *app) publish(ctx context.Context, cfg settings, c *clip) error {
	k := c.Kills[0]
	if c.PlayerMessage != "" {
		if !isCloudinaryVideo(c.Video) {
			return errPlayerChanged
		}
	} else if c.Video == "" {
		card, err := cfg.verifiedCard(ctx, k)
		if err != nil {
			return err
		}
		if c.PostAsThread && card.hasThread() {
			return errThreadTaken
		}
		video, err := a.uploadClip(ctx, cfg, c)
		if err != nil {
			return err
		}
		a.mu.Lock()
		c.Video = video
		a.discardUpload(c)
		a.persist()
		a.mu.Unlock()
	} else if !c.PostAsThread {
		posts, err := cfg.botMessages(ctx, k.Time)
		if err != nil {
			return err
		}
		for _, m := range posts {
			if m.Reference.ID == k.Message && m.matchesReplay(c.Video) {
				return cfg.waitForPlayer(ctx, m, c.Video)
			}
		}
	}
	card, err := cfg.verifiedCard(ctx, k)
	if err != nil {
		return err
	}
	if isCloudinaryVideo(c.Video) && c.PlayerMessage == "" && (!c.PostAsThread || !card.hasThread()) {
		if err := checkCloudinaryVideo(ctx, c.Video); err != nil {
			return err
		}
	}
	if c.PostAsThread {
		return cfg.shareThread(ctx, card, c)
	}
	if c.PlayerMessage != "" {
		bot, err := cfg.botID(ctx)
		if err != nil {
			return err
		}
		return cfg.refreshPlayer(ctx, c, bot)
	}
	return cfg.reply(ctx, k, c.Video)
}

func (a *app) uploadClip(ctx context.Context, cfg settings, c *clip) (string, error) {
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
	a.mu.Lock()
	google, cloud, useCloudinary := a.Google, a.Cloud, a.UseCloudinary
	a.mu.Unlock()
	progress := func(n int64) {
		a.mu.Lock()
		a.progress = int(n * 100 / size)
		a.mu.Unlock()
	}
	if useCloudinary {
		return a.uploadCloudinary(ctx, cloud, c, file, size, hash, progress)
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
	return upload(ctx, c.Session, t.Access, file, size, resume, progress)
}
