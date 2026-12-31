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
		c.Phase = "shared"
	} else if c.autoPostStopped(a.AutoPost) {
		c.holdAutoPost()
	} else if errors.Is(err, errCloudSize) || errors.Is(err, errSplitFailed) {
		c.Error = err.Error()
		if c.Split != nil && c.Split.FirstURL != "" {
			c.Error += " Part 1 is already on Cloudinary. Check the Media Library before sharing again."
		}
		a.discardUpload(c)
		c.Phase, c.Automatic, c.Retries = "choose", false, 0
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
		c.Phase, c.RetryAt, c.Retries = "retry", pending.posted.Add(playerRefreshAge), 0
		c.Error = pending.Error()
		return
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
	resume := c.Video != ""
	if !resume {
		// Check every destination before uploading the one shared video.
		for _, k := range c.Kills {
			card, err := cfg.verifiedCard(ctx, k)
			if err != nil {
				return err
			}
			if c.PostAsThread && card.hasThread() {
				return errThreadTaken
			}
		}
		videos, err := a.uploadClip(ctx, cfg, c)
		if err != nil {
			return err
		}
		a.mu.Lock()
		c.Video = videos[0]
		if len(videos) == 2 {
			c.SecondVideo = videos[1]
		}
		a.discardUpload(c)
		a.persist()
		a.mu.Unlock()
	}
	return a.shareCards(ctx, cfg, c, resume)
}

// A slow Discord player on one card must not hold up the other post.
// Save each result separately so restarting never repeats a finished post.
func (a *app) shareCards(ctx context.Context, cfg settings, c *clip, resume bool) error {
	videos := []string{c.Video}
	if c.SecondVideo != "" {
		videos = append(videos, c.SecondVideo)
	}
	var next *pendingPlayer
	for i, k := range c.Kills {
		delivery := &c.cardDelivery
		if i == 1 {
			delivery = &c.SecondCard
		}
		if delivery.Delivered {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if delivery.PlayerMessage == "" || !time.Now().Before(delivery.PlayerPosted.Add(playerRefreshAge)) {
			post := discordPost{Kill: k, Videos: videos, PostAsThread: c.PostAsThread, PlayerMessage: delivery.PlayerMessage}
			err := cfg.postReplay(ctx, &post, resume)
			pending, loading := errors.AsType[*pendingPlayer](err)
			if err != nil && !loading {
				return err
			}
			if loading && delivery.PlayerMessage != "" {
				// The refresh was already attempted. Only check on retries.
				return &temporaryError{error: err}
			}
			a.mu.Lock()
			if loading {
				delivery.PlayerMessage, delivery.PlayerPosted = pending.id, pending.posted
			} else {
				*delivery = cardDelivery{Delivered: true}
			}
			a.persist()
			a.mu.Unlock()
		}
		if !delivery.Delivered && (next == nil || delivery.PlayerPosted.Before(next.posted)) {
			next = &pendingPlayer{delivery.PlayerMessage, delivery.PlayerPosted}
		}
	}
	if next != nil {
		return next
	}
	return nil
}

type discordPost struct {
	Kill          replay.Kill
	Videos        []string
	PostAsThread  bool
	PlayerMessage string
}

func (s settings) postReplay(ctx context.Context, post *discordPost, resume bool) error {
	k := post.Kill
	if post.PlayerMessage != "" {
		if !isCloudinaryVideo(post.Videos[0]) {
			return errPlayerChanged
		}
	} else if resume && !post.PostAsThread {
		posts, err := s.botMessages(ctx, k.Time)
		if err != nil {
			return err
		}
		for _, m := range posts {
			if m.Reference.ID == k.Message && m.matchesReplay(post.Videos) {
				return s.waitForPlayer(ctx, m, post.Videos)
			}
		}
	}
	card, err := s.verifiedCard(ctx, k)
	if err != nil {
		return err
	}
	if isCloudinaryVideo(post.Videos[0]) && post.PlayerMessage == "" && (!post.PostAsThread || !card.hasThread()) {
		if err := checkCloudinaryVideos(ctx, post.Videos); err != nil {
			return err
		}
	}
	if post.PostAsThread {
		return s.shareThread(ctx, card, post)
	}
	if post.PlayerMessage != "" {
		bot, err := s.botID(ctx)
		if err != nil {
			return err
		}
		return s.refreshPlayer(ctx, post, bot)
	}
	return s.reply(ctx, k, post.Videos)
}

func (a *app) uploadProgress(size int64) func(int64) {
	return func(n int64) {
		a.mu.Lock()
		a.progress = int(n * 100 / size)
		a.mu.Unlock()
	}
}

func (a *app) uploadClip(ctx context.Context, cfg settings, c *clip) ([]string, error) {
	if !c.validCut(c.Cut) {
		return nil, errors.New("review the recording before uploading")
	}
	source, err := c.open(cfg.Folder)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	file, size, hash := source, c.Size, ""
	if c.trimmed() {
		a.mu.Lock()
		a.progress = -1
		a.mu.Unlock()
		file, size, hash, err = a.openTrim(ctx, source, c)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		a.mu.Lock()
		a.progress = 0
		a.mu.Unlock()
	}
	a.mu.Lock()
	google, cloud, useCloudinary := a.Google, a.Cloud, a.UseCloudinary
	a.mu.Unlock()
	if useCloudinary {
		return a.uploadCloudinary(ctx, cloud, c, file, size, hash)
	}
	t, err := google.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {google.Refresh}})
	if err != nil {
		return nil, err
	}
	resume := c.Session != ""
	if !resume {
		session, err := startUpload(ctx, t.Access, c.Kills, size)
		if err != nil {
			return nil, fmt.Errorf("start upload: %w", err)
		}
		a.mu.Lock()
		c.Session, c.UploadHash = session, hash
		a.persist()
		a.mu.Unlock()
	}
	video, err := upload(ctx, c.Session, t.Access, file, size, resume, a.uploadProgress(size))
	return []string{video}, err
}
