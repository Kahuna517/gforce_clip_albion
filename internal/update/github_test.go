package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func response(code int, data []byte) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}
}

func releaseJSON(tag string, data []byte) string {
	return fmt.Sprintf(`{"tag_name":%q,"draft":false,"prerelease":false,"assets":[{"state":"uploaded","size":%d,"digest":"sha256:%x","name":%q,"browser_download_url":"https://untrusted.invalid/file"}]}`, tag, len(data), sha256.Sum256(data), Asset)
}

func feed(t *testing.T, c *Client, meta string, data []byte) *atomic.Int32 {
	t.Helper()
	got := new(atomic.Int32)
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.UserAgent() != "GSpot/v0.2.9" {
			t.Errorf("unexpected GitHub request %v", r)
		}
		switch r.URL.String() {
		case "https://api.github.com/repos/Kahuna517/gforce_clip_albion/releases/latest":
			return response(200, []byte(meta)), nil
		case "https://github.com/Kahuna517/gforce_clip_albion/releases/download/v0.2.10/" + Asset:
			res := response(http.StatusFound, nil)
			res.Header = http.Header{"Location": {"https://release-assets.githubusercontent.com/blob?token=short-lived"}}
			return res, nil
		case "https://release-assets.githubusercontent.com/blob?token=short-lived":
			got.Add(1)
			return response(200, data), nil
		default:
			t.Errorf("untrusted request %s", r.URL)
			return response(404, nil), nil
		}
	})
	return got
}

func newClient(t *testing.T, pub string) *Client {
	t.Helper()
	c, err := New(filepath.Join(t.TempDir(), "GSpot.exe"), "v0.2.9")
	if err != nil {
		t.Fatal(err)
	}
	c.publicKey = pub
	return c
}

func TestReleaseFilterAndDigest(t *testing.T) {
	data, pub := signedZip(t, "v0.2.10")
	meta := releaseJSON("v0.2.10", data)
	other, _ := signedZip(t, "v0.2.10")
	for _, tc := range []struct {
		name, meta, want string
		body             []byte
		downloads        int32
	}{
		{"current", releaseJSON("v0.2.9", data), "current", data, 0},
		{"downgrade", releaseJSON("v0.1.0", data), "current", data, 0},
		{"draft", strings.Replace(meta, `"draft":false`, `"draft":true`, 1), "invalid", data, 0},
		{"prerelease", strings.Replace(meta, `"prerelease":false`, `"prerelease":true`, 1), "invalid", data, 0},
		{"beta", releaseJSON("v1.0.0-beta", data), "invalid", data, 0},
		{"missing asset", strings.Replace(meta, Asset, "Source.zip", 1), "invalid", data, 0},
		{"missing hash", strings.Replace(meta, "sha256:", "", 1), "invalid", data, 0},
		{"oversize", strings.Replace(meta, fmt.Sprint(len(data)), fmt.Sprint(maxArchive+1), 1), "invalid", data, 0},
		{"wrong algorithm", strings.Replace(meta, "sha256:", "sha257:", 1), "invalid", data, 0},
		{"wrong hash", strings.Replace(meta, fmt.Sprintf("%x", sha256.Sum256(data)), strings.Repeat("0", 64), 1), "invalid", data, 1},
		{"truncated", meta, "invalid", data[:20], 1},
		{"wrong signer", releaseJSON("v0.2.10", other), "invalid", other, 1},
		{"good", meta, "ready", data, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, pub)
			count := feed(t, c, tc.meta, tc.body)
			c.check(t.Context())
			s := c.Status()
			if s.State != tc.want || s.Version != "v0.2.9" || count.Load() != tc.downloads {
				t.Fatal(s, count.Load())
			}
			download, err := os.ReadFile(filepath.Join(c.dir, pending))
			if tc.want == "ready" {
				if err != nil || !bytes.Equal(data, download) || s.Next != "v0.2.10" {
					t.Fatal("wrong package staged", err, s)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("unexpected pending update", err)
			}
		})
	}
}

func TestWrongTagForSignedArchive(t *testing.T) {
	data, pub := signedZip(t, "v0.2.8")
	c := newClient(t, pub)
	feed(t, c, releaseJSON("v0.2.10", data), data)
	c.check(t.Context())
	if c.Status().State != "invalid" {
		t.Fatal("trusted a relabelled release")
	}
}

func TestRedirectLimits(t *testing.T) {
	for _, address := range []string{"http://github.com/file", "https://github.com.evil.invalid/file",
		"https://evil@github.com/file", "https://localhost/", "https://github.com:9090/file"} {
		req, err := http.NewRequest(http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		if githubRedirect(req, nil) == nil {
			t.Fatal("unsafe update redirect", address)
		}
	}
}

func TestAutomaticChecksResumeAfterAnOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newClient(t, publisher)
		requests := 0
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 {
				return response(503, nil), nil
			}
			return response(200, []byte(`{"tag_name":"v0.2.9"}`)), nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go c.Run(ctx)
		synctest.Wait()
		if c.Status().State != "unavailable" {
			t.Fatal("expected an offline startup", c.Status())
		}
		time.Sleep(6*time.Hour - time.Second)
		synctest.Wait()
		if requests != 1 {
			t.Fatal("unnecessary GitHub requests", requests)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if requests != 2 || c.Status().State != "current" {
			t.Fatal("missed the scheduled check", requests, c.Status())
		}
	})
}

func TestStartupCheckManualRetryAndCancellation(t *testing.T) {
	c := newClient(t, publisher)
	var n atomic.Int32
	started := make(chan struct{})
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch n.Add(1) {
		case 1:
			return response(404, nil), nil
		case 2:
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		default:
			t.Error("overlapping or queued checks")
			return response(403, nil), nil
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	go func() { c.Run(ctx); close(stopped) }()
	deadline := time.Now().Add(2 * time.Second)
	for c.Status().State == "checking" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if c.Status().State != "unpublished" {
		t.Fatal("404 should explain a missing public release", c.Status())
	}
	c.CheckNow()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("manual check did not start")
	}
	c.CheckNow()
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("quit blocked by the updater")
	}
	if n.Load() != 2 || c.Status().State != "unavailable" {
		t.Fatal("bad check count or state", n.Load(), c.Status())
	}
}
