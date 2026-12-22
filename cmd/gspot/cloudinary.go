package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/cloudinary/cloudinary-go/v2"
	"github.com/cloudinary/cloudinary-go/v2/api"
	"github.com/cloudinary/cloudinary-go/v2/api/uploader"
	"github.com/cloudinary/cloudinary-go/v2/config"
)

// Use the free plan's per-video limit, measured in decimal MB.
const cloudLimit = 100_000_000

var (
	cloudName        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
	errCloudKeys     = errors.New("check the Cloudinary cloud name, API key and API secret")
	errCloudSize     = errors.New("this video exceeds the Cloudinary limit of 100 MB. Trim the replay before sharing")
	errCloudResponse = errors.New("Cloudinary did not confirm the MP4 link. Check the Media Library before retrying")
	errCloudRejected = errors.New("Cloudinary rejected the request. Check the account and upload settings")
	errCloudWait     = errors.New("wait for pending uploads or skip their retries before changing video accounts")
	errHostChanged   = errors.New("the video account changed. Check the selected host and try again")
)

type cloudinaryKeys struct {
	Name, Key, Secret string
}

func (s *state) videoHost() string {
	if s.UseCloudinary {
		return "cloudinary"
	}
	return "youtube"
}

func (s *state) connected() bool {
	if s.UseCloudinary {
		return s.Cloud.Name != ""
	}
	return s.Google.Refresh != ""
}

// Call with the queue locked. A change invalidates open editors and outstanding
// Google sign-ins. Keep the queue, finished links and other account intact.
func (a *app) selectHost(cloud bool) {
	a.UseCloudinary, a.connection, a.login = cloud, rand.Text(), login{}
	a.restoreReviews(true)
}

func (a *app) checkSwitch(connection string) error {
	if connection != a.connection {
		return errHostChanged
	}
	if !a.canSwitch() {
		return errCloudWait
	}
	return nil
}

func (a *app) connectCloudinary(ctx context.Context, keys cloudinaryKeys, connection string) error {
	a.mu.Lock()
	err := a.checkSwitch(connection)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	keys.Name = strings.TrimSpace(keys.Name)
	keys.Key = strings.TrimSpace(keys.Key)
	keys.Secret = strings.TrimSpace(keys.Secret)
	cld, err := keys.client()
	if err != nil {
		return err
	}
	// Check credentials without uploading a file or holding the queue lock.
	ping, err := cld.Admin.Ping(ctx)
	if err != nil {
		return cloudFailure(ctx, err)
	}
	if ping.Status != "ok" || ping.Error.Message != "" {
		return errCloudKeys
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.checkSwitch(connection); err != nil {
		return err
	}
	a.Cloud = keys
	a.selectHost(true)
	a.persist()
	return nil
}

func (k cloudinaryKeys) client() (*cloudinary.Cloudinary, error) {
	if !cloudName.MatchString(k.Name) || k.Key == "" || k.Secret == "" || strings.ContainsAny(k.Key, ":\r\n") {
		return nil, errCloudKeys
	}
	cld, err := cloudinary.NewFromConfiguration(config.Configuration{
		Cloud: config.Cloud{CloudName: k.Name, APIKey: k.Key, APISecret: k.Secret, SignatureAlgorithm: "sha256"},
		API:   config.API{UploadPrefix: "https://api.cloudinary.com", Timeout: 15, UploadTimeout: 15 * 60},
	})
	if err != nil {
		return nil, errCloudKeys
	}
	cld.Admin.Client = http.Client{Transport: cloudTransport{}, CheckRedirect: client.CheckRedirect}
	cld.Upload.Client = http.Client{Transport: cloudTransport{}, CheckRedirect: client.CheckRedirect}
	return cld, nil
}

// The SDK decodes error bodies as ordinary results. Keep HTTP status and
// Retry-After, and never put raw provider errors or credentials in the queue.
type cloudTransport struct{}

func (cloudTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	res, err := base.RoundTrip(req)
	if err != nil {
		return nil, &temporaryError{error: errors.New("could not reach Cloudinary")}
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403, 404:
		return nil, errCloudKeys
	case 413:
		return nil, errCloudSize
	case 408, 420, 429, 500, 502, 503, 504:
		return nil, &temporaryError{errors.New("Cloudinary is temporarily unavailable"), retryAfter(res.Header)}
	}
	return nil, errCloudRejected
}

func cloudFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if temporary, ok := errors.AsType[*temporaryError](err); ok {
		return temporary
	}
	for _, known := range []error{errCloudKeys, errCloudSize, errCloudRejected} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errCloudResponse
}

// Check the public URL itself before asking Discord to load a new player.
// Only read the MP4 header. Never send Cloudinary or Discord credentials here.
func checkCloudinaryVideo(ctx context.Context, video string) error {
	if !isCloudinaryVideo(video) {
		return errCloudResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, video, nil)
	if err != nil {
		return errCloudResponse
	}
	req.Header.Set("Range", "bytes=0-2047")
	res, err := client.Do(req)
	if err != nil {
		return connectionError(req, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return &temporaryError{error: errors.New("Cloudinary has not made the replay available yet"), after: retryAfter(res.Header)}
	}
	header, err := io.ReadAll(io.LimitReader(res.Body, 2048))
	if err != nil {
		return connectionError(req, err)
	}
	kind, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if kind != "video/mp4" || len(header) < 12 || string(header[4:8]) != "ftyp" {
		return errors.New("Cloudinary did not serve a valid MP4")
	}
	return nil
}

type cloudReader struct {
	io.Reader
	sent     int64
	progress func(int64)
}

func (r *cloudReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.sent += int64(n)
	r.progress(r.sent)
	return n, err
}

func (a *app) uploadCloudinary(ctx context.Context, keys cloudinaryKeys, c *clip, file io.ReaderAt, size int64, hash string, progress func(int64)) (string, error) {
	if size > cloudLimit {
		return "", errCloudSize
	}
	cld, err := keys.client()
	if err != nil {
		return "", err
	}
	k := c.Kills[0]
	if err := checkTitle(k.Title); err != nil {
		return "", err
	}
	// A lost response must retry the same asset without overwriting it.
	if c.Session == "" {
		a.mu.Lock()
		c.Session, c.UploadHash = "replay_"+rand.Text(), hash
		a.persist()
		a.mu.Unlock()
	}
	if !strings.HasPrefix(c.Session, "replay_") {
		return "", errHostChanged
	}
	reader := &cloudReader{Reader: io.NewSectionReader(file, 0, size), progress: progress}
	escape := strings.NewReplacer(`\`, `\\`, "|", `\|`, "=", `\=`)
	result, err := cld.Upload.Upload(ctx, reader, uploader.UploadParams{
		PublicID: c.Session, ResourceType: "video", Type: "upload", Overwrite: api.Bool(false),
		Context: api.CldAPIMap{"caption": escape.Replace(k.Title), "killboard": fmt.Sprintf("https://killboard-1.com/eu/event/%d", k.ID)},
	})
	if err != nil {
		return "", cloudFailure(ctx, err)
	}
	want := fmt.Sprintf("https://res.cloudinary.com/%s/video/upload/v%d/%s.mp4", keys.Name, result.Version, c.Session)
	if result.Error.Message != "" || result.PublicID != c.Session || result.ResourceType != "video" || result.Type != "upload" ||
		result.Format != "mp4" || int64(result.Bytes) != size || result.Version <= 0 || result.SecureURL != want {
		return "", errCloudResponse
	}
	return result.SecureURL, nil
}
