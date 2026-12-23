package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	repository = "Kahuna517/gforce_clip_albion"
	latestURL  = "https://api.github.com/repos/" + repository + "/releases/latest"
	checkEvery = 6 * time.Hour
)

type Status struct {
	Version string
	State   string
	Next    string
}

type Client struct {
	dir       string
	current   [3]uint64
	publicKey string
	http      *http.Client
	checkNow  chan struct{}
	mu        sync.Mutex
	status    Status
}

func New(exe, tag string) (*Client, error) {
	v, err := version(tag)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), "GSpot.exe") {
		return nil, errors.New("keep the application named GSpot.exe for automatic updates")
	}
	return &Client{
		dir: filepath.Dir(exe), current: v, publicKey: publisher,
		http:     &http.Client{Timeout: 90 * time.Second, CheckRedirect: githubRedirect},
		checkNow: make(chan struct{}, 1),
		status:   Status{Version: tag, State: "checking"},
	}, nil
}

func githubRedirect(req *http.Request, via []*http.Request) error {
	if len(via) <= 5 && req.URL.Scheme == "https" && req.URL.User == nil {
		switch req.URL.Host {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("unexpected GitHub redirect")
}

func (c *Client) Status() Status {
	if c == nil {
		return Status{Version: "dev", State: "disabled"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *Client) set(state, next string) {
	c.mu.Lock()
	c.status.State, c.status.Next = state, next
	c.mu.Unlock()
}

// The dashboard can request a check. It cannot supply a URL, tag or local path.
func (c *Client) CheckNow() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.status.State {
	case "checking", "downloading", "ready":
		return
	}
	select {
	case c.checkNow <- struct{}{}:
		c.status.State = "checking"
	default:
	}
}

func (c *Client) Run(ctx context.Context) {
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	// A damaged cache must not suppress the startup check on every launch.
	// Keep an installation error visible if the folder itself needs attention.
	if state := c.Status().State; state == "checking" || state == "invalid" {
		c.check(ctx)
	}
	for c.Status().State != "ready" {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-c.checkNow:
		}
		c.check(ctx)
	}
}

type release struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
	Assets            []struct {
		Name, Digest, State string
		Size                int64
	}
}

func (c *Client) check(ctx context.Context) {
	c.set("checking", "")
	raw, err := c.get(ctx, latestURL, 512<<10)
	if err != nil {
		if errors.Is(err, errNoRelease) {
			c.set("unpublished", "")
		} else {
			c.set("unavailable", "")
		}
		return
	}
	var r release
	if json.Unmarshal(raw, &r) != nil || r.Draft || r.Prerelease {
		c.set("invalid", "")
		return
	}
	next, err := version(r.Tag)
	if err != nil {
		c.set("invalid", "")
		return
	}
	if slices.Compare(next[:], c.current[:]) <= 0 {
		c.set("current", "")
		return
	}
	for _, file := range r.Assets {
		if file.Name != Asset {
			continue
		}
		if file.State != "uploaded" || file.Size <= 0 || file.Size > maxArchive ||
			!strings.HasPrefix(file.Digest, "sha256:") || len(file.Digest) != len("sha256:")+64 {
			break
		}
		c.set("downloading", r.Tag)
		url := "https://github.com/" + repository + "/releases/download/" + r.Tag + "/" + Asset
		data, err := c.get(ctx, url, file.Size)
		if err != nil {
			c.set("unavailable", "")
			return
		}
		if int64(len(data)) != file.Size || file.Digest != fmt.Sprintf("sha256:%x", sha256.Sum256(data)) {
			break
		}
		b, err := verify(data, c.publicKey)
		if err != nil || b.tag != r.Tag {
			break
		}
		if err := stage(c.dir, data); err != nil {
			c.set("writeFailed", "")
			return
		}
		c.set("ready", r.Tag)
		return
	}
	c.set("invalid", "")
}

var errNoRelease = errors.New("no public release")

func (c *Client) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "GSpot/"+c.Status().Version)
	if address == latestURL {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && address == latestURL {
		return nil, errNoRelease
	}
	if res.StatusCode != http.StatusOK || res.ContentLength > limit {
		return nil, errors.New("GitHub release unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("invalid GitHub response")
	}
	return data, nil
}
