package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

var client = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type temporaryError struct {
	error
	after time.Duration
}

func retryAfter(h http.Header) time.Duration {
	value := h.Get("Retry-After")
	if value == "" {
		return 0
	}
	if d, err := time.ParseDuration(value + "s"); err == nil {
		return max(0, d)
	}
	if when, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(when))
	}
	return 0
}

func connectionError(req *http.Request, err error) error {
	// The upload URL contains the private resumable session ID.
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err
	}
	wrapped := fmt.Errorf("%s: %w", req.Host, err)
	_, network := errors.AsType[net.Error](err)
	if req.Context().Err() == nil && (network || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		return &temporaryError{error: wrapped}
	}
	return wrapped
}

func jsonBody(body any) io.Reader {
	if body == nil {
		return nil
	}
	b, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return bytes.NewReader(b)
}

func send(req *http.Request, result any) (*http.Response, error) {
	res, err := client.Do(req)
	if err != nil {
		return nil, connectionError(req, err)
	}
	defer res.Body.Close()
	if res.StatusCode == 308 && req.Method == "PUT" {
		return res, nil
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		hint := ""
		switch {
		case res.StatusCode == 429:
			hint = " · rate limited"
		case req.Host == "discord.com" && res.StatusCode == 401:
			hint = " · check the bot token"
		case req.Host == "discord.com" && res.StatusCode == 403:
			hint = " · check the bot's channel permissions"
		case req.Host == "www.googleapis.com" && req.URL.Path == "/upload/youtube/v3/videos" && res.StatusCode == 400:
			hint = youtubeUploadHint(res.Body)
		case req.Host == "oauth2.googleapis.com" && (res.StatusCode == 400 || res.StatusCode == 401):
			hint = " · use Switch channel to sign in to YouTube again"
		}
		err := fmt.Errorf("%s: %s%s", req.Host, res.Status, hint)
		switch res.StatusCode {
		case 408, 429, 500, 502, 503, 504:
			return res, &temporaryError{err, retryAfter(res.Header)}
		}
		return res, err
	}
	if result != nil {
		if err := json.NewDecoder(res.Body).Decode(result); err != nil {
			return res, connectionError(req, err)
		}
	}
	return res, nil
}
