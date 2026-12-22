package main

import (
	"context"
	"errors"
	"time"
)

// Both stuck galleries we recovered became playable after about six minutes.
// Schedule one edit through the saved queue, leaving the worker free for other clips.
const playerRefreshAge = 6 * time.Minute

var errPlayerChanged = errors.New("the original Discord player is missing or changed. GSpot left it alone")

type pendingPlayer struct {
	id     string
	posted time.Time
}

func (p *pendingPlayer) Error() string {
	return "Discord has the video. The player is still loading."
}

func (m message) playerReady() bool {
	if len(m.Components) != 1 || m.Components[0].Type != mediaGalleryType || len(m.Components[0].Items) != 1 {
		return false
	}
	media := m.Components[0].Items[0].Media
	return media.ContentType == "video/mp4" && media.Width > 0 && media.Height > 0
}

// Refresh only the original bot's gallery. A lost edit response must never
// result in another post or a second edit of the same player.
func (s settings) refreshPlayer(ctx context.Context, c *clip, botID string) error {
	k := c.Kills[0]
	channel, reference, kind := s.Channel, k.Message, 19
	if c.PostAsThread {
		channel, reference, kind = k.Message, "", 0
	}
	path := "/channels/" + channel + "/messages/" + c.PlayerMessage
	matches := func(m message) bool {
		return m.ID == c.PlayerMessage && m.ChannelID == channel && m.Type == kind && m.Reference.ID == reference &&
			m.Author.Bot && m.Author.ID == botID && len(m.Attachments) == 0 && len(m.Embeds) == 0 &&
			len(m.Components) == 1 && m.matchesReplay(c.Video)
	}
	var current message
	if err := s.discord(ctx, "GET", path, nil, &current); err != nil {
		return err
	}
	if !matches(current) {
		return errPlayerChanged
	}
	if current.playerReady() {
		return nil
	}
	description := k.Killer + " vs " + k.Victim + " · Replay"
	item := current.Components[0].Items[0]
	if item.Description == description {
		return s.waitForPlayer(ctx, current, c.Video)
	}
	if current.EditedAt != nil || item.Description != replayDescription {
		return errPlayerChanged
	}
	if err := checkCloudinaryVideo(ctx, c.Video); err != nil {
		return err
	}
	body := map[string]any{
		"components":       replayGallery(c.Video, description),
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	var updated message
	if err := s.discord(ctx, "PATCH", path, body, &updated); err != nil {
		return err
	}
	if !matches(updated) || updated.Components[0].Items[0].Description != description {
		return errPlayerChanged
	}
	return s.waitForPlayer(ctx, updated, c.Video)
}
