package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gspot/internal/replay"
)

// A confirmed first upload is not a shareable replay until part two succeeds.
type cloudSplit struct {
	Hashes   [2]string
	FirstURL string `json:",omitempty"`
}

var (
	errSplitFailed  = errors.New("could not make two playable MP4 parts. Choose a shorter cut")
	errSplitChanged = errors.New("a saved replay part is missing or changed. Check the Cloudinary Media Library before starting another upload")
)

func (a *app) partPath(id string, part int) string {
	return filepath.Join(a.trimDir, fmt.Sprintf("%s-part%d.mp4", id, part))
}

func (a *app) removeParts(id string) {
	if a.trimDir == "" {
		return
	}
	for part := 1; part <= 2; part++ {
		removeTemporary(a.partPath(id, part))
	}
}

type splitFile struct {
	file     *os.File
	size     int64
	hash     string
	duration time.Duration
}

func (a *app) openPart(c *clip, i int) (splitFile, error) {
	f, err := openClip(a.partPath(c.ID, i+1))
	if errors.Is(err, os.ErrNotExist) {
		if c.Split != nil {
			return splitFile{}, errSplitChanged
		}
		return splitFile{}, errSplitFailed
	}
	if err != nil {
		return splitFile{}, err
	}
	size, hash, err := measureUpload(f)
	if err == nil && c.Split != nil && hash != c.Split.Hashes[i] {
		err = errSplitChanged
	}
	if err == nil && size > cloudLimit {
		err = errCloudSize
	}
	var duration time.Duration
	if err == nil {
		duration, err = replay.Duration(f, size)
		if err != nil {
			err = errSplitFailed
		}
	}
	if err != nil {
		f.Close()
		return splitFile{}, err
	}
	return splitFile{f, size, hash, duration}, nil
}

// One split point produces two independent MP4s. FFmpeg moves the boundary
// to the next keyframe and copies the original video and audio packets.
func (a *app) splitReplay(ctx context.Context, c *clip, input string) error {
	if err := os.MkdirAll(a.trimDir, 0700); err != nil {
		return err
	}
	midpoint := float64(c.Cut.EndMS-c.Cut.StartMS) / 2000
	return runFFmpeg(ctx, "split", "-i", input, "-map", "0:v:0", "-map", "0:a?",
		"-map_metadata", "-1", "-map_chapters", "-1", "-c", "copy", "-f", "segment",
		"-segment_times", fmt.Sprintf("%.6f", midpoint), "-reset_timestamps", "1",
		"-segment_format_options", "movflags=+faststart", "-segment_start_number", "1",
		filepath.Join(a.trimDir, c.ID+"-part%d.mp4"))
}

func (a *app) uploadParts(ctx context.Context, keys cloudinaryKeys, c *clip, file *os.File, hash string) ([]string, error) {
	if c.Split == nil {
		// Remove incomplete output if splitting or either preflight check fails.
		defer func() {
			if c.Split == nil {
				a.removeParts(c.ID)
			}
		}()
		a.mu.Lock()
		a.progress = -2
		a.mu.Unlock()
		if err := a.splitReplay(ctx, c, file.Name()); err != nil {
			return nil, err
		}
	}

	// Validate both actual MP4s before sending any bytes to Cloudinary.
	first, err := a.openPart(c, 0)
	if err != nil {
		return nil, err
	}
	defer first.file.Close()
	second, err := a.openPart(c, 1)
	if err != nil {
		return nil, err
	}
	defer second.file.Close()
	expected := time.Duration(c.Cut.EndMS-c.Cut.StartMS) * time.Millisecond
	if (first.duration + second.duration - expected).Abs() > 200*time.Millisecond {
		return nil, errSplitFailed
	}
	if c.Split == nil {
		a.startCloudUpload(c, hash, &cloudSplit{Hashes: [2]string{first.hash, second.hash}})
	}

	progress := a.uploadProgress(first.size + second.size)
	if c.Split.FirstURL == "" {
		progress(0)
		link, err := keys.uploadFile(ctx, c, first.file, first.size, 1, progress)
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		c.Split.FirstURL = link
		a.persist()
		a.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	progress(first.size)
	link, err := keys.uploadFile(ctx, c, second.file, second.size, 2, func(n int64) { progress(first.size + n) })
	if err != nil {
		return nil, err
	}
	return []string{c.Split.FirstURL, link}, nil
}
