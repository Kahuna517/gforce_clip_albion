package main

import (
	"context"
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
	since, nextPoll      time.Time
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
		case "waiting", "choose", "ready", "failed":
			c.Phase, c.Error = "skipped", ""
		}
	}
	a.Live, a.since = live, now
	a.nextPoll = time.Time{}
	a.scanError, a.pollError = "", ""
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

func (a *app) poll(ctx context.Context, now time.Time) {
	a.mu.Lock()
	from := a.earliest(now)
	if from.IsZero() || now.Before(a.nextPoll) || a.scanError != "" {
		a.mu.Unlock()
		return
	}
	s, since := a.Settings, a.since
	a.nextPoll = now.Add(time.Minute)
	a.mu.Unlock()

	kills, err := s.kills(ctx, from, a.cache)
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.since.Equal(since) {
		return
	}
	if err != nil {
		a.pollError = err.Error()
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			a.scan(now)
			a.poll(ctx, now)
			a.publishNext(ctx)
		}
	}
}

func (a *app) publishNext(ctx context.Context) {
	a.mu.Lock()
	var c *clip
	if a.Live {
		for _, item := range a.Clips {
			if item.Phase == "ready" {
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
	ctx, cancel := context.WithCancel(ctx)
	a.active, a.cancel, a.progress = c.ID, cancel, 0
	a.mu.Unlock()

	err := a.publish(ctx, cfg, google, c)
	cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active, a.cancel = "", nil
	if err == nil {
		c.Phase = "shared"
	} else if c.Phase == "ready" {
		c.Phase, c.Error = "failed", err.Error()
	}
	a.persist()
}

func (a *app) publish(ctx context.Context, cfg settings, google youtube, c *clip) error {
	k := c.Kills[0]
	if err := cfg.verify(ctx, k); err != nil {
		return err
	}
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
		video, err := a.uploadClip(ctx, cfg, google, c)
		if err != nil {
			return err
		}
		a.mu.Lock()
		c.Session, c.Video = "", video
		a.persist()
		a.mu.Unlock()
		if err := cfg.verify(ctx, k); err != nil {
			return err
		}
	}
	return cfg.reply(ctx, k, c.Video)
}

func (a *app) uploadClip(ctx context.Context, cfg settings, google youtube, c *clip) (string, error) {
	file, err := c.open(cfg.Folder)
	if err != nil {
		return "", err
	}
	defer file.Close()
	t, err := google.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {google.Refresh}})
	if err != nil {
		return "", err
	}
	resume := c.Session != ""
	if !resume {
		session, err := startUpload(ctx, t.Access, c.Kills[0], c.Size)
		if err != nil {
			return "", fmt.Errorf("start upload: %w", err)
		}
		a.mu.Lock()
		c.Session = session
		a.persist()
		a.mu.Unlock()
	}
	return upload(ctx, c.Session, t.Access, file, c.Size, resume, func(n int64) {
		a.mu.Lock()
		a.progress = int(n * 100 / c.Size)
		a.mu.Unlock()
	})
}
