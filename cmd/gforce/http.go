package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

var client = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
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
		// The upload URL contains the private resumable session ID.
		var e *url.Error
		if errors.As(err, &e) {
			err = e.Err
		}
		return nil, fmt.Errorf("%s: %w", req.Host, err)
	}
	defer res.Body.Close()
	if res.StatusCode == 308 && req.Method == "PUT" {
		return res, nil
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		hint := ""
		switch {
		case res.StatusCode == 429:
			hint = " · rate limited, retry after " + res.Header.Get("Retry-After") + " seconds"
		case req.Host == "discord.com" && res.StatusCode == 401:
			hint = " · check the bot token"
		case req.Host == "discord.com" && res.StatusCode == 403:
			hint = " · check the bot's channel permissions"
		case req.Host == "oauth2.googleapis.com":
			hint = " · reconnect YouTube with your Desktop app credentials"
		}
		return res, fmt.Errorf("%s: %s%s", req.Host, res.Status, hint)
	}
	if result != nil {
		if err := json.NewDecoder(res.Body).Decode(result); err != nil {
			return res, fmt.Errorf("%s: %w", req.Host, err)
		}
	}
	return res, nil
}
