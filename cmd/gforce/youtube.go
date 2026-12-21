package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
)

type youtube struct {
	ID      string `json:"client_id"`
	Secret  string `json:"client_secret"`
	Refresh string `json:"refresh_token"`
}

type login struct {
	Google                    youtube
	State, Verifier, Callback string
}

func (l *login) start(google youtube, callback string) string {
	*l = login{google, rand.Text(), rand.Text() + rand.Text(), callback}
	challenge := sha256.Sum256([]byte(l.Verifier))
	return "https://accounts.google.com/o/oauth2/v2/auth?" + url.Values{
		"client_id": {google.ID}, "redirect_uri": {callback}, "response_type": {"code"},
		"scope": {"https://www.googleapis.com/auth/youtube.upload"}, "access_type": {"offline"},
		"state": {l.State}, "prompt": {"select_account consent"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])},
	}.Encode()
}

type tokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

func (y youtube) token(ctx context.Context, values url.Values) (tokens, error) {
	values.Set("client_id", y.ID)
	values.Set("client_secret", y.Secret)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://oauth2.googleapis.com/token", strings.NewReader(values.Encode()))
	if err != nil {
		return tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t tokens
	if _, err := send(req, &t); err != nil {
		return t, err
	}
	if t.Access == "" {
		return t, errors.New("Google returned no access token")
	}
	return t, nil
}

func (l login) finish(ctx context.Context, code string) (youtube, error) {
	t, err := l.Google.token(ctx, url.Values{
		"grant_type": {"authorization_code"}, "redirect_uri": {l.Callback},
		"code": {code}, "code_verifier": {l.Verifier},
	})
	if err != nil {
		return youtube{}, err
	}
	if t.Refresh == "" {
		return youtube{}, errors.New("Google did not grant offline access. Reconnect YouTube")
	}
	l.Google.Refresh = t.Refresh
	return l.Google, nil
}

func shortSilver(amount int64) string {
	switch {
	case amount >= 999_500_000:
		return fmt.Sprintf("%.2fb", float64(amount)/1e9)
	case amount >= 999_500:
		return fmt.Sprintf("%.2fm", float64(amount)/1e6)
	case amount >= 1000:
		return fmt.Sprintf("%dk", (amount+500)/1000)
	default:
		return strconv.FormatInt(amount, 10)
	}
}

func suggestedTitle(k replay.Kill) string {
	title := fmt.Sprintf("Albion Online | %s vs %s", k.Killer, k.Victim)
	if k.KillerIP > 0 && k.VictimIP > 0 {
		title += fmt.Sprintf(" | IP %d vs %d", k.KillerIP, k.VictimIP)
	}
	if k.Silver > 0 {
		title += " | ~" + shortSilver(k.Silver) + " silver"
	}
	return title
}

func checkTitle(title string) error {
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 100 || strings.ContainsAny(title, "<>\r\n") {
		return errors.New("use a YouTube title of 1–100 characters without angle brackets or line breaks")
	}
	return nil
}

func startUpload(ctx context.Context, access string, k replay.Kill, size int64) (string, error) {
	if err := checkTitle(k.Title); err != nil {
		return "", err
	}
	body := map[string]any{
		"snippet": map[string]string{
			"title":       k.Title,
			"description": fmt.Sprintf("https://killboard-1.com/eu/event/%d", k.ID),
		},
		"status": map[string]string{"privacyStatus": "unlisted"},
	}
	const endpoint = "https://www.googleapis.com/upload/youtube/v3/videos?uploadType=resumable&part=snippet,status&notifySubscribers=false"
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, jsonBody(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Upload-Content-Type", "video/mp4")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	res, err := send(req, nil)
	if err != nil {
		return "", err
	}
	session, err := res.Location()
	if err != nil || session.Scheme != "https" || !strings.HasSuffix(session.Hostname(), ".googleapis.com") {
		return "", errors.New("YouTube returned an invalid upload address")
	}
	return session.String(), nil
}

var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,25}$`)
var errUploadExpired = errors.New("YouTube upload expired. Check YouTube Studio for an existing video before using Retry upload to start over")

func upload(ctx context.Context, session, access string, file io.ReaderAt, size int64, resume bool, progress func(int64)) (string, error) {
	const chunkSize = 4 << 20
	var offset int64
	for offset < size {
		n := min(size-offset, chunkSize)
		var data io.Reader
		span := fmt.Sprintf("bytes */%d", size)
		if !resume {
			data = io.NewSectionReader(file, offset, n)
			span = fmt.Sprintf("bytes %d-%d/%d", offset, offset+n-1, size)
		}
		req, err := http.NewRequestWithContext(ctx, "PUT", session, data)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Content-Range", span)
		if !resume {
			req.ContentLength = n
			req.Header.Set("Content-Type", "video/mp4")
		}
		var video struct {
			ID     string
			Status struct{ PrivacyStatus, UploadStatus string }
		}
		res, err := send(req, &video)
		if err != nil {
			if res != nil && res.StatusCode == http.StatusNotFound {
				return "", errUploadExpired
			}
			return "", err
		}
		if res.StatusCode != 308 {
			if !videoID.MatchString(video.ID) || video.Status.PrivacyStatus != "unlisted" ||
				(video.Status.UploadStatus != "uploaded" && video.Status.UploadStatus != "processed") {
				return "", errors.New("YouTube did not confirm an unlisted video. Check YouTube Studio before retrying")
			}
			return video.ID, nil
		}
		var next int64
		if value := res.Header.Get("Range"); value != "" {
			position, ok := strings.CutPrefix(value, "bytes=0-")
			last, err := strconv.ParseUint(position, 10, 63)
			if !ok || err != nil || int64(last) >= size-1 {
				return "", errors.New("invalid YouTube upload position")
			}
			next = int64(last) + 1
		}
		if !resume && (next <= offset || next > offset+n) {
			return "", errors.New("YouTube did not acknowledge the uploaded bytes")
		}
		offset, resume = next, false
		progress(offset)
		if delay := retryAfter(res.Header); delay > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	return "", errors.New("empty replay")
}
