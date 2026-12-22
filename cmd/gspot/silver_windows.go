package main

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zn-chen/sysocr"
	"golang.org/x/sys/windows"
)

// The silver figure exists only in the card image. Zero means no verified
// estimate. The reviewer can still enter the value in the title.
func cardSilver(ctx context.Context, m message, id, fame int64) int64 {
	if fame <= 0 {
		return 0
	}
	event := strconv.FormatInt(id, 10)
	for _, embed := range m.Embeds {
		match := eventLink.FindStringSubmatch(embed.URL)
		if match == nil || match[1] != event {
			continue
		}
		u, err := url.Parse(embed.Image.URL)
		if err != nil || u.Scheme != "https" || u.Host != "cdn.discordapp.com" || u.User != nil ||
			!strings.HasPrefix(u.Path, "/attachments/") || !strings.HasPrefix(path.Base(u.Path), event+"_") {
			return 0
		}
		// Fetch the public image separately. Never send the bot token to the CDN.
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return 0
		}
		res, err := client.Do(req)
		if err != nil {
			return 0
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return 0
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if err != nil {
			return 0
		}
		return readCard(data, fame)
	}
	return 0
}

var roUninitialize = windows.NewLazySystemDLL("combase.dll").NewProc("RoUninitialize")

func readCard(data []byte, fame int64) int64 {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 1200 || cfg.Height < 600 || cfg.Height > 4096 {
		return 0
	}
	card, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return 0
	}
	// KillBoard#1 uses a fixed header above a variable-height inventory.
	// Read just the two amounts, excluding the icons, names and build prices.
	rows := image.NewGray(image.Rect(0, 0, 240, 100))
	draw.Draw(rows, image.Rect(0, 0, 240, 50), card, image.Pt(480, 146), draw.Src)
	draw.Draw(rows, image.Rect(0, 50, 240, 100), card, image.Pt(480, 276), draw.Src)
	text, err := recognizeText(rows)
	if err != nil {
		return 0
	}
	return parseCardRows(text, fame)
}

func recognizeText(img *image.Gray) (string, error) {
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&buf, img); err != nil {
		return "", err
	}
	// sysocr initializes WinRT on the calling thread. Balance that call
	// before releasing the thread to the Go scheduler.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, err := sysocr.Recognize(sysocr.Options{Input: sysocr.Input{Data: buf.Bytes()}})
	roUninitialize.Call()
	if err != nil {
		return "", err
	}
	return result.Text, nil
}

var cardAmount = regexp.MustCompile(`^[1-9][0-9]{0,2}(,[0-9]{3}){0,3}$`)

func parseCardRows(text string, fame int64) int64 {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 2 {
		return 0
	}
	var amounts [2]int64
	for i, line := range lines {
		line = strings.ReplaceAll(strings.TrimSpace(line), ", ", ",")
		if !cardAmount.MatchString(line) {
			return 0
		}
		amounts[i], _ = strconv.ParseInt(strings.ReplaceAll(line, ",", ""), 10, 64)
	}
	if amounts[0] != fame {
		return 0
	}
	return amounts[1]
}
