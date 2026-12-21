package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kahuna517/gforce_clip_albion/internal/replay"
	"golang.org/x/sys/windows"
)

const address = "127.0.0.1:47816"
const origin = "http://" + address

//go:embed index.html
var page []byte

func main() {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "GForceClipAlbion")
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	path := filepath.Join(dir, "state.dpapi")
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		log.Fatalf("Cannot open %s. Check whether GForce is already running. %v", origin, err)
	}
	a := &app{
		since: time.Now(), cache: make(map[int64]replay.Event),
		trimDir: filepath.Join(dir, "trims"), connection: rand.Text(),
		saveState: func(s *state) error { return s.save(path) },
	}
	if err := a.load(path); err != nil {
		log.Fatal(err)
	}
	if a.restoreReviews(false) {
		a.persist()
	}
	go a.run(context.Background())
	fmt.Printf("GForce · Albion EU\nOpen %s in your browser.\nKeep this window open while playing. Press Ctrl+C to stop.\n", origin)
	if err := windows.ShellExecute(0, nil, windows.StringToUTF16Ptr(origin), nil, nil, windows.SW_SHOWNORMAL); err != nil {
		log.Print("Open the address above to view your replays.")
	}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.Serve(listener))
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Host != address || (r.Method == "POST" && r.Header.Get("Origin") != origin) {
		http.Error(w, "Local requests only", http.StatusForbidden)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/" && r.URL.Query().Has("state"):
		a.callback(w, r)
	case r.Method == "GET" && r.URL.Path == "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	case r.Method == "GET" && r.URL.Path == "/status":
		a.status(w)
	case (r.Method == "GET" || r.Method == "HEAD") && r.URL.Path == "/media":
		a.media(w, r)
	case r.Method == "POST":
		next, err := a.action(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(next)
	default:
		http.NotFound(w, r)
	}
}

func (a *app) status(w http.ResponseWriter) {
	a.mu.Lock()
	defer a.mu.Unlock()
	clips := make([]recording, 0, len(a.Clips))
	for i := len(a.Clips) - 1; i >= 0; i-- {
		clips = append(clips, a.Clips[i].recording)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"Folder": a.Settings.Folder, "Player": a.Settings.Player, "Example": a.Settings.Example,
		"Sample": a.Settings.Sample, "Live": a.Live, "Connected": a.Google.Refresh != "",
		"Clips": clips, "Active": a.active, "Progress": a.progress, "Wait": settle.Seconds(),
		"Connection": a.connection, "CanSwitch": a.canSwitch(),
		"Error": strings.TrimSpace(a.scanError + " " + a.pollError),
	})
}

func (a *app) action(w http.ResponseWriter, r *http.Request) (string, error) {
	var in struct {
		Folder, Player, Example, Token string
		Installed                      youtube
		Live                           bool
		ID                             string
		Event                          int64
		Cut                            *cut
		Title                          string
		Connection                     string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&in); err != nil {
		return "", errors.New("invalid request")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch r.URL.Path {
	case "/settings":
		if a.Live {
			return "", errors.New("stop sharing before changing settings")
		}
		s := settings{
			Folder: strings.Trim(strings.TrimSpace(in.Folder), `"`), Player: strings.TrimSpace(in.Player),
			Example: strings.TrimSpace(in.Example), Token: strings.TrimSpace(in.Token),
		}
		if s.Token == "" {
			s.Token = a.Settings.Token
		}
		if s.Token == "" || s.Player == "" || !filepath.IsAbs(s.Folder) {
			return "", errors.New("enter an absolute folder path, Albion character and Discord bot token")
		}
		if _, err := os.ReadDir(s.Folder); err != nil {
			return "", err
		}
		if err := s.check(r.Context()); err != nil {
			return "", err
		}
		a.Settings = s
		a.setMode(false, time.Now())
	case "/youtube", "/switch":
		if !a.canSwitch() {
			return "", errors.New("wait for pending uploads or skip their retries before switching YouTube channels")
		}
		if r.URL.Path == "/switch" {
			in.Installed = youtube{ID: a.Google.ID, Secret: a.Google.Secret}
		}
		if in.Installed.ID == "" || in.Installed.Secret == "" {
			return "", errors.New("select the Google Desktop app JSON file")
		}
		return a.login.start(in.Installed, origin), nil
	case "/mode":
		if in.Live && (a.Google.Refresh == "" || a.Settings.Channel == "") {
			return "", errors.New("connect Discord and YouTube first")
		}
		if in.Live != a.Live {
			a.setMode(in.Live, time.Now())
		}
	case "/choose":
		if in.Event != 0 && in.Connection != a.connection {
			return "", errors.New("the YouTube connection changed. Reopen this clip to confirm sharing")
		}
		if err := a.choose(in.ID, in.Event, in.Cut, in.Title); err != nil {
			return "", err
		}
		if in.Event == 0 {
			a.clearSkipped()
		}
	default:
		return "", errors.New("unknown action")
	}
	a.persist()
	return "", nil
}

func (a *app) callback(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login.State == "" || r.URL.Query().Get("state") != a.login.State {
		http.Error(w, "Invalid sign-in. Return to GForce to try again.", http.StatusBadRequest)
		return
	}
	pending := a.login
	a.login = login{}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Redirect(w, r, "/?youtube=cancelled", http.StatusSeeOther)
		return
	}
	if !a.canSwitch() {
		http.Error(w, "An upload was queued during sign-in. Your connection is unchanged. Return to GForce after the upload finishes.", http.StatusConflict)
		return
	}
	google, err := pending.finish(r.Context(), code)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	a.Google, a.connection = google, rand.Text()
	a.restoreReviews(true)
	a.persist()
	http.Redirect(w, r, "/?youtube=connected", http.StatusSeeOther)
}
