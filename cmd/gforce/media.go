package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
)

// ServeContent handles byte ranges for seeking. Never accept a path from
// the browser or keep the queue locked while the player reads the file.
func (a *app) media(w http.ResponseWriter, r *http.Request) {
	site, from := r.Header.Get("Sec-Fetch-Site"), r.Header.Get("Origin")
	if (site != "" && site != "same-origin") || (from != "" && from != origin) {
		http.Error(w, "Open the player in GForce", http.StatusForbidden)
		return
	}
	id := r.URL.Query().Get("id")
	a.mu.Lock()
	folder := a.Settings.Folder
	var item recording
	for _, c := range a.Clips {
		if c.ID == id {
			item = c.recording
			break
		}
	}
	a.mu.Unlock()
	if item.ID == "" || item.Duration <= 0 {
		http.NotFound(w, r)
		return
	}
	f, err := item.open(folder)
	if err != nil {
		http.Error(w, "The original recording was moved or changed", http.StatusConflict)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, item.Name, item.End, f)
}

var errLostCut = errors.New("the saved cut is missing or changed. Check YouTube Studio for an existing video before using Retry upload to rebuild the cut")

func renderCut(ctx context.Context, input, output string, part cut) error {
	ffmpeg, err := exec.LookPath("ffmpeg.exe")
	if err != nil {
		return errors.New("FFmpeg is missing. Install FFmpeg, restart GForce and retry the upload")
	}
	seconds := func(ms int64) string { return fmt.Sprintf("%d.%03d", ms/1000, ms%1000) }
	// Re-encode so the cut can begin between keyframes. Copying packets
	// would include earlier footage even when the preview excluded it.
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-ss", seconds(part.StartMS), "-threads", "4", "-i", input, "-t", seconds(part.EndMS-part.StartMS),
		"-map", "0:v:0", "-map", "0:a:0?", "-map_metadata", "-1", "-map_chapters", "-1",
		"-c:v", "libx264", "-threads", "4", "-preset", "veryfast", "-crf", "18", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", output)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if data, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("FFmpeg could not trim the clip (%w) %s", err, strings.TrimSpace(string(data)))
	}
	return nil
}

// A YouTube session is tied to exact bytes. Keep its file outside the
// watch folder and check it before resuming, including across restarts.
func (a *app) openTrim(ctx context.Context, source *os.File, c *clip) (*os.File, int64, string, error) {
	path := filepath.Join(a.trimDir, c.ID+".mp4")
	if c.Session == "" {
		if err := os.MkdirAll(a.trimDir, 0700); err != nil {
			return nil, 0, "", err
		}
		if err := renderCut(ctx, source.Name(), path, *c.Cut); err != nil {
			return nil, 0, "", err
		}
	}
	f, err := openClip(path)
	if c.Session != "" && errors.Is(err, os.ErrNotExist) {
		return nil, 0, "", errLostCut
	}
	if err != nil {
		return nil, 0, "", fmt.Errorf("cannot open the trimmed video: %w", err)
	}
	digest := sha256.New()
	size, err := io.Copy(digest, f)
	hash := fmt.Sprintf("%x", digest.Sum(nil))
	if err == nil && c.Session != "" && hash != c.UploadHash {
		err = errLostCut
	}
	if err == nil {
		var duration time.Duration
		duration, err = replay.Duration(f, size)
		expected := time.Duration(c.Cut.EndMS-c.Cut.StartMS) * time.Millisecond
		if err == nil && (duration-expected).Abs() > 100*time.Millisecond {
			err = errors.New("trimmed duration does not match the selection")
		}
	}
	if err != nil {
		f.Close()
		return nil, 0, "", err
	}
	return f, size, hash, nil
}

func (a *app) discardUpload(c *clip) {
	c.Session, c.UploadHash = "", ""
	if a.trimDir != "" && c.trimmed() {
		err := os.Remove(filepath.Join(a.trimDir, c.ID+".mp4"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("Could not remove temporary cut: %v", err)
		}
	}
}
