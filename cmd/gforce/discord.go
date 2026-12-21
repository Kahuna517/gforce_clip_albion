package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
)

const discordAPI = "https://discord.com/api/v10"

var (
	messageLink = regexp.MustCompile(`^https://discord\.com/channels/([0-9]+)/([0-9]+)/([0-9]+)$`)
	eventLink   = regexp.MustCompile(`^https://killboard-1\.com/eu/event/([1-9][0-9]*)/?$`)
)

type settings struct {
	Folder, Player, Example string
	Token, Channel, Author  string
	Sample                  string
}

type message struct {
	ID        string
	Timestamp time.Time
	Content   string
	Reference struct {
		ID string `json:"message_id"`
	} `json:"message_reference"`
	Author struct {
		ID  string
		Bot bool
	}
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

func (s settings) discord(ctx context.Context, path string, body, result any) error {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, discordAPI+"/channels/"+s.Channel+"/messages"+path, jsonBody(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+s.Token)
	req.Header.Set("User-Agent", "DiscordBot (https://github.com/Kahuna517/gforce_clip_albion, 1.0)")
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
	if err := s.discord(ctx, "/"+link[3], nil, &m); err != nil {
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
		if err := s.discord(ctx, query, nil, &messages); err != nil {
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
	seen := make(map[int64]bool)
	for _, m := range posts {
		if m.Author.ID != s.Author {
			continue
		}
		ids := m.eventIDs()
		if len(ids) != 1 || seen[ids[0]] {
			continue
		}
		id := ids[0]
		seen[id] = true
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
			kills = append(kills, k)
		}
		cache[id] = e
	}
	return kills, nil
}

func (s settings) verify(ctx context.Context, k replay.Kill) error {
	var m message
	if err := s.discord(ctx, "/"+k.Message, nil, &m); err != nil {
		return err
	}
	ids := m.eventIDs()
	if m.ID != k.Message || !m.Author.Bot || m.Author.ID != s.Author || len(ids) != 1 || ids[0] != k.ID {
		return errors.New("the original KillBoard post has changed")
	}
	return nil
}

func (s settings) reply(ctx context.Context, k replay.Kill, video string) error {
	return s.discord(ctx, "", map[string]any{
		"content":           "https://youtu.be/" + video,
		"message_reference": map[string]any{"message_id": k.Message, "fail_if_not_exists": true},
		"allowed_mentions":  map[string]any{"parse": []string{}, "replied_user": false},
		"nonce":             video, "enforce_nonce": true,
	}, nil)
}
