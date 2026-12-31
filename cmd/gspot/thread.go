package main

import (
	"context"
	"errors"
	"fmt"
)

const (
	replayThreadName      = "🎬 Watch replay"
	publicThread          = 11
	threadCreated         = 18
	threadStarter         = 21
	hasThreadFlag         = 1 << 5
	suppressNotifications = 1 << 12
)

var errThreadTaken = errors.New("this kill already has a thread. For a normal reply, untick Post as a thread under Sharing, then review the clip again")

type replayThread struct {
	ID, Name string
	GuildID  string `json:"guild_id"`
	ParentID string `json:"parent_id"`
	OwnerID  string `json:"owner_id"`
	Type     int
	Meta     *struct{ Archived, Locked bool } `json:"thread_metadata"`
}

func (m message) hasThread() bool {
	return m.Flags&hasThreadFlag != 0
}

func (s settings) botID(ctx context.Context) (string, error) {
	var bot discordAuthor
	if err := s.discord(ctx, "GET", "/users/@me", nil, &bot); err != nil {
		return "", err
	}
	if !bot.Bot || bot.ID == "" {
		return "", errors.New("could not identify the GSpot Discord bot")
	}
	return bot.ID, nil
}

// Discord gives a public thread the ID of its starter message. After a lost
// response or a restart, continue only in this bot's thread on this card.
func (s settings) shareThread(ctx context.Context, card message, c *discordPost) error {
	if card.ChannelID != s.Channel || card.ID == "" || card.Timestamp.IsZero() {
		return errors.New("cannot identify the KillBoard message for this thread")
	}
	if c.PlayerMessage != "" && !card.hasThread() {
		return errPlayerChanged
	}
	botID, err := s.botID(ctx)
	if err != nil {
		return err
	}
	path := "/channels/" + card.ID
	var thread replayThread
	if card.hasThread() {
		if err := s.discord(ctx, "GET", path, nil, &thread); err != nil {
			return fmt.Errorf("check replay thread: %w", err)
		}
	} else {
		body := map[string]any{"name": replayThreadName, "auto_archive_duration": 60}
		if err := s.discord(ctx, "POST", s.messagesPath()+"/"+card.ID+"/threads", body, &thread); err != nil {
			return fmt.Errorf("create replay thread: %w", err)
		}
	}
	if thread.ID != card.ID || thread.ParentID != s.Channel || thread.Type != publicThread ||
		thread.GuildID == "" || thread.OwnerID != botID || thread.Name != replayThreadName ||
		thread.Meta == nil || thread.Meta.Locked {
		return errors.New("the thread is locked or does not match this bot’s Watch replay thread")
	}
	if err := s.postInThread(ctx, thread, c, card.hasThread()); err != nil {
		return fmt.Errorf("post replay in thread: %w", err)
	}
	if !thread.Meta.Archived {
		var archived replayThread
		if err := s.discord(ctx, "PATCH", path, map[string]bool{"archived": true}, &archived); err != nil {
			return fmt.Errorf("replay posted, could not archive thread: %w", err)
		}
		if archived.ID != card.ID || archived.Meta == nil || !archived.Meta.Archived {
			return errors.New("replay posted, but Discord did not confirm the thread closed")
		}
	}
	if err := s.removeThreadNotice(ctx, card, thread); err != nil {
		return fmt.Errorf("replay archived, could not clean up the thread notice: %w", err)
	}
	return nil
}

func (s settings) postInThread(ctx context.Context, thread replayThread, c *discordPost, resume bool) error {
	videos := c.Videos
	path := "/channels/" + thread.ID + "/messages"
	isReplay := func(m message) bool {
		return m.ID != "" && m.Type == 0 && m.ChannelID == thread.ID && m.Author.Bot && m.Author.ID == thread.OwnerID && m.matchesReplay(videos)
	}
	if resume {
		var messages []message
		if err := s.discord(ctx, "GET", path+"?limit=100", nil, &messages); err != nil {
			return err
		}
		var found message
		for _, m := range messages {
			if isReplay(m) && found.ID == "" {
				found = m
			} else if m.Type != threadStarter {
				return errors.New("the thread contains other messages. GSpot left it alone")
			}
		}
		if c.PlayerMessage != "" {
			if found.ID != c.PlayerMessage {
				return errPlayerChanged
			}
			if !found.playerReady() {
				if thread.Meta.Archived {
					return errPlayerChanged
				}
				return s.refreshPlayer(ctx, c, thread.OwnerID)
			}
		}
		if found.ID != "" {
			return s.waitForPlayer(ctx, found, videos)
		}
		if thread.Meta.Archived {
			return errors.New("the archived thread has no matching replay. GSpot left it alone")
		}
	}
	body := replayMessage(videos, "clip-"+thread.ID, suppressNotifications)
	var posted message
	if err := s.discord(ctx, "POST", path, body, &posted); err != nil {
		return err
	}
	if !isReplay(posted) {
		return errors.New("Discord did not confirm the replay in the selected thread")
	}
	return s.waitForPlayer(ctx, posted, videos)
}

// Older cards can produce a separate type-18 system notice in the parent.
// Never delete a reply, the kill card or another user's notice.
func (s settings) removeThreadNotice(ctx context.Context, card message, thread replayThread) error {
	posts, err := s.botMessages(ctx, card.Timestamp)
	if err != nil {
		return err
	}
	for _, m := range posts {
		if m.Type == threadCreated && m.ID != "" && m.ID != card.ID && m.ChannelID == s.Channel &&
			m.Author.ID == thread.OwnerID && m.Content == replayThreadName &&
			m.Reference.ChannelID == thread.ID && m.Reference.GuildID == thread.GuildID {
			return s.discord(ctx, "DELETE", s.messagesPath()+"/"+m.ID, nil, nil)
		}
	}
	return nil
}
