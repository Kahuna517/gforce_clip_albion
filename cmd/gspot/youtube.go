package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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

	"gspot/internal/replay"
)

type youtube struct {
	ID      string `json:"client_id"`
	Secret  string `json:"client_secret"`
	Refresh string `json:"refresh_token"`
}

type login struct {
	Google                    youtube
	State, Verifier, Callback string
	FromGuide                 bool
}

func (l login) returnURL(result string) string {
	path := "/?youtube=" + result
	if l.FromGuide {
		path += "&setup=youtube"
	}
	return path
}

func (l *login) start(google youtube, callback string, fromGuide bool) string {
	*l = login{Google: google, State: rand.Text(), Verifier: rand.Text() + rand.Text(), Callback: callback, FromGuide: fromGuide}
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
	// Choose the suffix after rounding so 999,999 becomes 1m.
	var step int64
	switch {
	case amount >= 1_000_000_000:
		step = 50_000_000
	case amount >= 25_000:
		step = 50_000
	case amount >= 1_000:
		// Avoid showing a positive estimate as 0k.
		step = 1_000
	default:
		return strconv.FormatInt(amount, 10)
	}
	rounded := (amount + step/2) / step * step
	switch {
	case rounded >= 1_000_000_000:
		return strconv.FormatFloat(float64(rounded)/1e9, 'f', -1, 64) + "b"
	case rounded >= 1_000_000:
		return strconv.FormatFloat(float64(rounded)/1e6, 'f', -1, 64) + "m"
	default:
		return strconv.FormatInt(rounded/1_000, 10) + "k"
	}
}

func suggestedTitle(k replay.Kill) string {
	title := fmt.Sprintf("Albion Online | %s vs %s", k.Killer, k.Victim)
	if k.KillerIP > 0 && k.VictimIP > 0 {
		title += fmt.Sprintf(" | IP %d vs %d", k.KillerIP, k.VictimIP)
	}
	if k.Silver > 0 {
		title += " | " + shortSilver(k.Silver) + " silver"
	}
	return title
}

func uploadTitle(kills []replay.Kill) string {
	if len(kills) == 2 {
		return fmt.Sprintf("Albion Online | Double kill | %s vs %s & %s", kills[0].Killer, kills[0].Victim, kills[1].Victim)
	}
	return kills[0].Title
}

func killBoardLink(id int64) string {
	return fmt.Sprintf("https://killboard-1.com/eu/event/%d", id)
}

func checkTitle(title string) error {
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 100 || strings.ContainsAny(title, "<>\r\n") {
		return errors.New("use a video title of 1–100 characters without angle brackets or line breaks")
	}
	return nil
}

// Only report known YouTube reasons. Never store a raw service response in the queue.
func youtubeUploadHint(body io.Reader) string {
	var failure struct {
		Error struct{ Errors []struct{ Reason string } }
	}
	if json.NewDecoder(io.LimitReader(body, 16<<10)).Decode(&failure) != nil {
		return ""
	}
	for _, issue := range failure.Error.Errors {
		switch issue.Reason {
		case "uploadLimitExceeded":
			return " · YouTube says this channel has reached its daily upload limit"
		case "invalidTitle":
			return " · YouTube rejected the video title"
		case "invalidDescription":
			return " · YouTube rejected the video description"
		case "invalidVideoMetadata":
			return " · YouTube rejected the video details"
		}
	}
	return ""
}

func startUpload(ctx context.Context, access string, kills []replay.Kill, size int64) (string, error) {
	title := uploadTitle(kills)
	if err := checkTitle(title); err != nil {
		return "", err
	}
	var links []string
	for _, k := range kills {
		links = append(links, killBoardLink(k.ID))
	}
	body := map[string]any{
		"snippet": map[string]string{
			"title":       title,
			"description": strings.Join(links, "\n"),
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
