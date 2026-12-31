package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"gspot/internal/replay"
	"gspot/internal/update"
)

const address = "127.0.0.1:47816"
const origin = "http://" + address

// Only signed release builds enable updates. See build.ps1.
var version = "dev"

//go:embed index.html
var page []byte

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version)
		return
	}
	if err := runGSpot(); err != nil {
		fatalError(err)
	}
}

func runGSpot() error {
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		if errors.Is(err, windows.WSAEADDRINUSE) && trayRunning() {
			openDashboard()
			return nil
		}
		return fmt.Errorf("cannot open %s. Check whether another copy is running. %w", origin, err)
	}
	defer listener.Close()
	var updates *update.Client
	if version != "dev" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		updates, err = update.New(exe, version)
		if err != nil {
			return err
		}
		exit, err := updates.ApplyPending(func() error {
			if err := listener.Close(); err != nil {
				return err
			}
			cmd := exec.Command(exe)
			if err := cmd.Start(); err != nil {
				return fmt.Errorf("could not launch the update. Reopen GSpot.exe: %w", err)
			}
			cmd.Process.Release()
			return nil
		})
		if exit {
			return err
		}
		// Recoverable update failures are shown on the dashboard.
	}
	dir, err := prepareProfile(os.Getenv("LOCALAPPDATA"))
	if err != nil {
		return fmt.Errorf("cannot open the GSpot profile: %w", err)
	}
	path := filepath.Join(dir, "state.dpapi")
	a := &app{
		updates:     updates,
		openPackets: startPacketReader,
		since:       time.Now(), cache: make(map[int64]replay.Event),
		trimDir: filepath.Join(dir, "trims"), connection: rand.Text(),
		saveState: func(s *state) error { return s.save(path) },
	}
	if err := a.load(path); err != nil {
		return fmt.Errorf("cannot load GSpot settings: %w", err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t := &tray{open: openDashboard, language: a.language}
	defer t.close()
	if err := t.init(); err != nil {
		return err
	}
	if err := t.addIcon(); err != nil {
		return err
	}
	reviewsChanged := a.restoreReviews(false)
	identified := a.identifyExistingClips()
	a.mu.Lock()
	if a.restoreCapture() || reviewsChanged || identified {
		a.persist()
	}
	a.mu.Unlock()
	return a.serve(listener, t)
}

func (a *app) serve(listener net.Listener, t *tray) error {
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second}
	var jobs sync.WaitGroup
	var serverErr error
	jobs.Go(func() { a.run(ctx) })
	if a.updates != nil {
		jobs.Go(func() { a.updates.Run(ctx) })
	}
	jobs.Go(func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			serverErr = err
			postMessage.Call(t.data.window, wmClose, 0, 0)
		}
	})
	t.open()
	trayErr := t.loop()
	cancel()
	server.Close()
	a.mu.Lock()
	a.stopSaving()
	if a.stopCapture != nil {
		a.stopCapture()
	}
	a.mu.Unlock()
	jobs.Wait()
	return errors.Join(trayErr, serverErr)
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
	case r.Method == "POST" && r.URL.Path == "/setup-checks":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(checkSetup(r.Context()))
	case r.Method == "POST":
		next, err := a.action(w, r)
		if err != nil {
			http.Error(w, uiMessage(a.language(), err.Error()), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(next)
	default:
		http.NotFound(w, r)
	}
}

func (a *app) language() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Language
}

func (a *app) status(w http.ResponseWriter) {
	a.mu.Lock()
	defer a.mu.Unlock()
	type dashboardClip struct {
		recording
		VideoURL        string
		PlayerCheck     bool `json:",omitempty"`
		DoubleKill      bool `json:",omitempty"`
		PartOneUploaded bool `json:",omitempty"`
	}
	clips := make([]dashboardClip, 0, len(a.Clips))
	for i := len(a.Clips) - 1; i >= 0; i-- {
		c := a.Clips[i]
		item := c.recording
		// Old size warnings referred to the former single-file limit.
		if item.Phase == "choose" && item.Error == "this video exceeds the Cloudinary limit of 100 MB. Trim the replay before sharing" {
			item.Error = ""
		}
		item.Error = uiMessage(a.Language, item.Error)
		check := item.Phase == "retry" && c.Retries == 0 && (c.PlayerMessage != "" || c.SecondCard.PlayerMessage != "")
		clips = append(clips, dashboardClip{
			recording: item, VideoURL: videoURL(item.Video), PlayerCheck: check,
			DoubleKill: len(c.DetectedVictims) == 2, PartOneUploaded: c.Split != nil && c.Split.FirstURL != "",
		})
	}
	capture := a.capture
	capture.Warning = uiMessage(a.Language, capture.Warning)
	capture.Result = uiMessage(a.Language, capture.Result)
	length := a.replayLength()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"Folder": a.Settings.Folder, "Player": a.Settings.Player, "Example": a.Settings.Example,
		"Sample": a.Settings.Sample, "Live": a.Live, "Connected": a.connected(),
		"VideoHost": a.videoHost(), "YouTubeConnected": a.Google.Refresh != "",
		"CloudName": a.Cloud.Name, "CloudLimit": cloudLimit,
		"Clips": clips, "Active": a.active, "Progress": a.progress, "Wait": settle.Seconds(),
		"Connection": a.connection, "CanSwitch": a.canSwitch(),
		"PreferThread": a.PreferThread, "Language": a.Language,
		"AutoPost": a.AutoPost.enabled(), "AutoKills": a.AutoPost.Kills, "AutoAssists": a.AutoPost.Assists,
		"CaptureMode": a.CaptureMode, "Capture": capture,
		"MinPvPFame":      a.MinPvPFame,
		"Update":          a.updates.Status(),
		"PostKillSeconds": a.postKillDelay().Seconds(), "MaxPostKillSeconds": maxPostKillSeconds,
		"ReplaySeconds": length.Seconds(), "DoubleKillWait": doubleKillWait(length).Seconds(),
		"Error": uiMessage(a.Language, strings.TrimSpace(a.scanError+" "+a.pollError)),
	})
}

func (a *app) action(w http.ResponseWriter, r *http.Request) (string, error) {
	var in struct {
		Folder, Player, Example, Token   string
		Installed                        youtube
		Cloud                            cloudinaryKeys
		VideoHost                        string
		FromGuide                        bool
		Live                             bool
		ID                               string
		Phase                            string
		DeleteVideo                      *bool
		Event                            int64
		Cut                              *cut
		Title                            string
		Connection                       string
		CaptureMode                      *string
		PostKillSeconds                  int
		MinPvPFame                       *uint32
		PreferThread                     *bool
		AutoPost, AutoKills, AutoAssists *bool
		Confirmed                        bool
		Language                         string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&in); err != nil {
		return "", errors.New("invalid request")
	}
	if r.URL.Path == "/updates/check" {
		a.updates.CheckNow()
		return "", nil
	}
	if r.URL.Path == "/cloudinary" {
		return "", a.connectCloudinary(r.Context(), in.Cloud, in.Connection)
	}
	if r.URL.Path == "/check-folder" || r.URL.Path == "/settings" {
		in.Folder = strings.Trim(strings.TrimSpace(in.Folder), `"`)
		in.Player = strings.TrimSpace(in.Player)
		if err := checkRecordingFolder(in.Folder, in.Player); err != nil {
			return "", err
		}
		if r.URL.Path == "/check-folder" {
			return "", nil
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch r.URL.Path {
	case "/settings":
		if a.Live {
			return "", errors.New("stop sharing before changing settings")
		}
		s := settings{
			Folder: in.Folder, Player: in.Player,
			Example: strings.TrimSpace(in.Example), Token: strings.TrimSpace(in.Token),
		}
		if s.Token == "" {
			s.Token = a.Settings.Token
		}
		if s.Token == "" {
			return "", errors.New("enter the Discord bot token")
		}
		if err := s.check(r.Context()); err != nil {
			return "", err
		}
		if s.Folder != a.Settings.Folder || s.Player != a.Settings.Player {
			a.disableCapture()
		}
		a.Settings = s
		a.setMode(false, time.Now())
	case "/capture":
		if in.CaptureMode == nil {
			return "", errors.New("choose a capture mode")
		}
		if err := a.setCapture(r.Context(), *in.CaptureMode); err != nil {
			return "", err
		}
	case "/capture-delay":
		if in.PostKillSeconds < 1 || in.PostKillSeconds > maxPostKillSeconds {
			return "", fmt.Errorf("choose a delay from 1 to %d seconds after a kill", maxPostKillSeconds)
		}
		a.PostKillSeconds = in.PostKillSeconds
	case "/capture-fame":
		if in.MinPvPFame == nil {
			return "", errors.New("enter a minimum PvP fame amount or 0 to turn off the filter")
		}
		a.MinPvPFame = *in.MinPvPFame
	case "/video-host":
		if err := a.checkSwitch(in.Connection); err != nil {
			return "", err
		}
		if in.VideoHost == a.videoHost() {
			return "", nil
		}
		switch {
		case in.VideoHost == "cloudinary" && a.Cloud.Name != "":
			a.selectHost(true)
		case in.VideoHost == "youtube" && a.Google.Refresh != "":
			a.selectHost(false)
		default:
			return "", errors.New("connect the selected video account first")
		}
	case "/youtube", "/switch":
		if !a.canSwitch() {
			return "", errCloudWait
		}
		if r.URL.Path == "/switch" {
			in.Installed = youtube{ID: a.Google.ID, Secret: a.Google.Secret}
		}
		if in.Installed.ID == "" || in.Installed.Secret == "" {
			return "", errors.New("select the Google Desktop app JSON file")
		}
		return a.login.start(in.Installed, origin, in.FromGuide), nil
	case "/language":
		if in.Language != "en" && in.Language != "ru" {
			return "", errors.New("choose English or Russian")
		}
		a.Language = in.Language
	case "/auto-post":
		if in.AutoPost == nil || in.AutoKills == nil || in.AutoAssists == nil {
			return "", errors.New("choose the auto-post settings")
		}
		if *in.AutoPost {
			if !a.Live || !a.connected() || a.Settings.Channel == "" {
				return "", errors.New("enable sharing before auto-posting")
			}
			if in.Connection != a.connection {
				return "", errHostChanged
			}
			if !*in.AutoKills && !*in.AutoAssists {
				return "", errors.New("select kills or assists for auto-post")
			}
			// A tab that has not refreshed yet must not silently re-enable a role.
			if !in.Confirmed && ((*in.AutoKills && a.AutoPost.KillsSince.IsZero()) || (*in.AutoAssists && a.AutoPost.AssistsSince.IsZero())) {
				return "", errors.New("auto-post settings changed. Check the selected events and try again")
			}
		}
		a.setAutoPost(*in.AutoPost, *in.AutoKills, *in.AutoAssists, time.Now())
	case "/thread-mode":
		if in.PreferThread == nil {
			return "", errors.New("choose whether to post replays as threads")
		}
		a.PreferThread = *in.PreferThread
	case "/mode":
		if in.Live && (!a.connected() || a.Settings.Channel == "") {
			return "", errors.New("connect Discord and a video account first")
		}
		if in.Live != a.Live {
			a.setMode(in.Live, time.Now())
		}
	case "/remove":
		if in.ID == "" || in.Phase == "" || in.DeleteVideo == nil || *in.DeleteVideo && !in.Confirmed {
			return "", errors.New("choose how to remove the replay and confirm permanent deletion separately")
		}
		if err := a.removeClip(in.ID, in.Phase, *in.DeleteVideo); err != nil {
			return "", err
		}
	case "/choose":
		if in.Event != 0 && in.Connection != a.connection {
			return "", errors.New("the video account changed. Reopen this clip to confirm sharing")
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
		http.Error(w, uiMessage(a.Language, "Invalid sign-in. Return to GSpot to try again."), http.StatusBadRequest)
		return
	}
	pending := a.login
	a.login = login{}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Redirect(w, r, pending.returnURL("cancelled"), http.StatusSeeOther)
		return
	}
	if !a.canSwitch() {
		http.Error(w, uiMessage(a.Language, "An upload was queued during sign-in. Your connection is unchanged. Return to GSpot after the upload finishes."), http.StatusConflict)
		return
	}
	google, err := pending.finish(r.Context(), code)
	if err != nil {
		http.Error(w, uiMessage(a.Language, err.Error()), http.StatusBadGateway)
		return
	}
	a.Google = google
	a.selectHost(false)
	a.persist()
	http.Redirect(w, r, pending.returnURL("connected"), http.StatusSeeOther)
}
