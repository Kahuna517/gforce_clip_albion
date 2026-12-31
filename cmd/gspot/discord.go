package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gspot/internal/replay"
)

const (
	discordAPI        = "https://discord.com/api/v10"
	mediaGalleryType  = 12
	componentsV2      = 1 << 15
	replayDescription = "Albion Online replay"
)

var (
	messageLink = regexp.MustCompile(`^https://discord\.com/channels/([0-9]+)/([0-9]+)/([0-9]+)$`)
	eventLink   = regexp.MustCompile(`^https://killboard-1\.com/eu/event/([1-9][0-9]*)/?$`)
)

type settings struct {
	Folder, Player, Example string
	Token, Channel, Author  string
	Sample                  string
}

type discordAuthor struct {
	ID  string
	Bot bool
}

type discordComponent struct {
	Type  int           `json:"type"`
	Items []galleryItem `json:"items"`
}

type galleryItem struct {
	Media struct {
		URL         string `json:"url"`
		ContentType string `json:"content_type,omitempty"`
		Width       int    `json:"width,omitempty"`
		Height      int    `json:"height,omitempty"`
	} `json:"media"`
	Description string `json:"description"`
}

type message struct {
	ID          string
	ChannelID   string `json:"channel_id"`
	Type        int
	Flags       uint64
	Timestamp   time.Time
	EditedAt    *time.Time `json:"edited_timestamp"`
	Attachments []struct{}
	Content     string
	Components  []discordComponent
	Author      discordAuthor
	Reference   struct {
		ID        string `json:"message_id"`
		ChannelID string `json:"channel_id"`
		GuildID   string `json:"guild_id"`
	} `json:"message_reference"`
	Embeds []struct {
		URL   string
		Image struct{ URL string }
	}
}

func (m message) eventIDs() []int64 {
	var ids []int64
	for _, embed := range m.Embeds {
		if match := eventLink.FindStringSubmatch(embed.URL); match != nil {
			if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (s settings) messagesPath() string {
	return "/channels/" + s.Channel + "/messages"
}

func (s settings) discord(ctx context.Context, method, path string, body, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, discordAPI+path, jsonBody(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+s.Token)
	req.Header.Set("User-Agent", "DiscordBot (https://gspot, 1.0)")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	_, err = send(req, result)
	return err
}

func (s *settings) check(ctx context.Context) error {
	link := messageLink.FindStringSubmatch(s.Example)
	if link == nil {
		return errors.New("use Copy Message Link on a KillBoard post in Discord")
	}
	s.Channel = link[2]
	var m message
	if err := s.discord(ctx, "GET", s.messagesPath()+"/"+link[3], nil, &m); err != nil {
		return err
	}
	ids := m.eventIDs()
	if m.ID != link[3] || !m.Author.Bot || m.Author.ID == "" || len(ids) != 1 {
		return errors.New("no single EU KillBoard event found in that bot message. Check the message link and enable Message Content Intent")
	}
	e, err := albionEvent(ctx, ids[0])
	if err != nil {
		return err
	}
	s.Author = m.Author.ID
	s.Sample = e.Killer.Name + " → " + e.Victim.Name
	return nil
}

func albionEvent(ctx context.Context, id int64) (replay.Event, error) {
	var e replay.Event
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://gameinfo-ams.albiononline.com/api/gameinfo/events/%d", id), nil)
	if err != nil {
		return e, err
	}
	if _, err := send(req, &e); err != nil {
		return e, fmt.Errorf("Albion event %d: %w", id, err)
	}
	if e.EventID != id || e.TimeStamp.IsZero() || e.Type == "" || e.Killer.Name == "" || e.Victim.Name == "" {
		return e, fmt.Errorf("Albion event %d is incomplete", id)
	}
	return e, nil
}

func (s settings) botMessages(ctx context.Context, since time.Time) ([]message, error) {
	var posts []message
	query := "?limit=100"
	for {
		var messages []message
		if err := s.discord(ctx, "GET", s.messagesPath()+query, nil, &messages); err != nil {
			return nil, err
		}
		for _, m := range messages {
			if m.Timestamp.IsZero() {
				return nil, errors.New("Discord returned an incomplete message history")
			}
			if m.Timestamp.Before(since) {
				return posts, nil
			}
			if m.Author.Bot {
				posts = append(posts, m)
			}
		}
		if len(messages) < 100 {
			return posts, nil
		}
		query = "?limit=100&before=" + messages[len(messages)-1].ID
	}
}

func (s settings) kills(ctx context.Context, since time.Time, cache map[int64]replay.Event) ([]replay.Kill, error) {
	posts, err := s.botMessages(ctx, since)
	if err != nil {
		return nil, err
	}
	var kills []replay.Kill
	seen := make(map[int64]int)
	for _, m := range posts {
		if m.Author.ID != s.Author {
			continue
		}
		ids := m.eventIDs()
		if len(ids) != 1 {
			continue
		}
		id := ids[0]
		if i, ok := seen[id]; ok {
			if kills[i].Message != m.ID {
				kills[i].MultipleCards = true
			}
			continue
		}
		e, cached := cache[id]
		if !cached {
			e, err = albionEvent(ctx, id)
			if err != nil {
				return nil, err
			}
		}
		if k, ok := e.ForPlayer(s.Player, m.ID); ok {
			if !cached && !k.Time.Before(since) {
				e.CardSilver = cardSilver(ctx, m, id, e.TotalVictimKillFame)
				k.Silver = e.CardSilver
			}
			seen[id] = len(kills)
			kills = append(kills, k)
		}
		cache[id] = e
	}
	return kills, nil
}

func (s settings) verifiedCard(ctx context.Context, k replay.Kill) (message, error) {
	var m message
	if err := s.discord(ctx, "GET", s.messagesPath()+"/"+k.Message, nil, &m); err != nil {
		return message{}, err
	}
	ids := m.eventIDs()
	if m.ID != k.Message || !m.Author.Bot || m.Author.ID != s.Author || len(ids) != 1 || ids[0] != k.ID {
		return message{}, errors.New("the original KillBoard post has changed")
	}
	return m, nil
}

// The saved video determines the host, even after the user switches accounts.
func isCloudinaryVideo(video string) bool {
	return strings.HasPrefix(video, "https://res.cloudinary.com/")
}

func videoURL(video string) string {
	if video == "" || isCloudinaryVideo(video) {
		return video
	}
	return "https://youtu.be/" + video
}

func partDescription(description string, index, count int) string {
	if count == 1 {
		return description
	}
	return fmt.Sprintf("%s · Part %d of %d", description, index+1, count)
}

func replayGallery(videos []string, description string) []discordComponent {
	items := make([]galleryItem, len(videos))
	for i, video := range videos {
		items[i].Media.URL = video
		items[i].Description = partDescription(description, i, len(videos))
	}
	return []discordComponent{{Type: mediaGalleryType, Items: items}}
}

func replayMessage(videos []string, nonce string, flags int) map[string]any {
	body := map[string]any{
		"allowed_mentions": map[string]any{"parse": []string{}, "replied_user": false},
		"nonce":            nonce, "enforce_nonce": true,
	}
	if isCloudinaryVideo(videos[0]) {
		body["components"] = replayGallery(videos, replayDescription)
		flags |= componentsV2
	} else {
		body["content"] = videoURL(videos[0])
	}
	if flags != 0 {
		body["flags"] = flags
	}
	return body
}

func (m message) matchesReplay(videos []string) bool {
	if len(m.Components) == 0 {
		// YouTube and earlier Cloudinary shares used plain links.
		return len(videos) == 1 && m.Content == videoURL(videos[0])
	}
	// Discord fills in video dimensions later. The source URL is available immediately.
	if m.Content != "" || m.Flags&componentsV2 == 0 || len(m.Components) != 1 {
		return false
	}
	gallery := m.Components[0]
	if gallery.Type != mediaGalleryType || len(videos) == 0 || len(gallery.Items) != len(videos) {
		return false
	}
	for i, video := range videos {
		if !isCloudinaryVideo(video) || gallery.Items[i].Media.URL != video {
			return false
		}
	}
	return true
}

// A gallery can have a proxy URL while Discord still reports a 0x0 video.
// Only close the thread after this same message has video metadata.
func (s settings) waitForPlayer(ctx context.Context, posted message, videos []string) error {
	if len(posted.Components) == 0 {
		return nil // Plain links have no player to check.
	}
	if posted.ID == "" || posted.ChannelID == "" || !posted.Author.Bot || posted.Author.ID == "" || posted.Timestamp.IsZero() {
		return errors.New("Discord did not identify the replay message")
	}
	path := "/channels/" + posted.ChannelID + "/messages/" + posted.ID
	current := posted
	for attempt := 0; ; attempt++ {
		if current.ID != posted.ID || current.ChannelID != posted.ChannelID || current.Author != posted.Author ||
			current.Reference.ID != posted.Reference.ID || len(current.Components) != 1 || !current.matchesReplay(videos) {
			return errors.New("the Discord replay message changed while the player was loading")
		}
		if current.playerReady() {
			return nil
		}
		if attempt == 4 {
			return &pendingPlayer{posted.ID, posted.Timestamp}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second << attempt):
		}
		current = message{}
		if err := s.discord(ctx, "GET", path, nil, &current); err != nil {
			return err
		}
	}
}

func (s settings) reply(ctx context.Context, k replay.Kill, videos []string) error {
	// The same video can be posted on two different cards in succession.
	body := replayMessage(videos, "clip-"+k.Message, 0)
	body["message_reference"] = map[string]any{"message_id": k.Message, "fail_if_not_exists": true}
	if !isCloudinaryVideo(videos[0]) {
		return s.discord(ctx, "POST", s.messagesPath(), body, nil)
	}
	var posted message
	if err := s.discord(ctx, "POST", s.messagesPath(), body, &posted); err != nil {
		return err
	}
	if posted.ChannelID != s.Channel || posted.Reference.ID != k.Message || !posted.matchesReplay(videos) {
		return errors.New("Discord did not confirm the replay on the selected KillBoard post")
	}
	return s.waitForPlayer(ctx, posted, videos)
}
