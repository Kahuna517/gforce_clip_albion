package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gspot/internal/replay"
)

var testCloud = cloudinaryKeys{"test-cloud", "private-key", "private-secret"}

func TestCloudinaryAccountSwitch(t *testing.T) {
	a := testPostApp()
	a.setAutoPost(true, true, false, endTime)
	pings, code := 0, 401
	mockHTTP(t, func(r *http.Request) *http.Response {
		key, secret, basic := r.BasicAuth()
		if r.Method != "GET" || r.URL.String() != "https://api.cloudinary.com/v1_1/test-cloud/ping" || !basic || key != testCloud.Key || secret != testCloud.Secret {
			t.Fatal("unexpected credential check", r.Method, r.URL.Path)
		}
		pings++
		if code != 200 {
			return response(code, `{"error":{"message":"private-secret"}}`)
		}
		return response(code, `{"status":"ok"}`)
	})
	connect := func(cloud cloudinaryKeys, connection string) int {
		w := request(a, "POST", "/cloudinary", map[string]any{"Cloud": cloud, "Connection": connection})
		if strings.Contains(w.Body.String(), "private-") {
			t.Fatal("credentials in response")
		}
		return w.Code
	}
	old := a.connection
	bad := testCloud
	bad.Name = "a/../other"
	if connect(bad, old) != 400 || connect(testCloud, "stale") != 400 || pings != 0 {
		t.Fatal("invalid credentials or stale tab reached Cloudinary")
	}
	if connect(testCloud, old) != 400 || a.Cloud.Name != "" || !a.AutoPost.enabled() || a.connection != old {
		t.Fatal("rejected sign-in changed the account")
	}
	a.active = "busy"
	if connect(testCloud, old) != 400 || pings != 1 {
		t.Fatal("active upload allowed a switch")
	}
	a.active, a.login.State, code = "", "pending", 200
	if connect(testCloud, old) != 200 || a.Cloud != testCloud || !a.UseCloudinary || a.Google.Refresh == "" || a.connection == old || a.login.State != "" ||
		a.AutoPost.enabled() || !a.Live || pings != 2 {
		t.Fatal("connection or approval state")
	}
	status := request(a, "GET", "/status", nil).Body.String()
	for _, want := range []string{`"VideoHost":"cloudinary"`, `"CloudName":"test-cloud"`, `"YouTubeConnected":true`, `"Connected":true`} {
		if !strings.Contains(status, want) || strings.Contains(status, "private-") {
			t.Fatal("unsafe or missing cloud status", want)
		}
	}
	change := func(host, connection string) int {
		return request(a, "POST", "/video-host", map[string]string{"VideoHost": host, "Connection": connection}).Code
	}
	if change("youtube", old) != 400 || change("unknown", a.connection) != 400 || !a.UseCloudinary {
		t.Fatal("stale or invalid switch")
	}
	k := testPostEvent("Kill")
	c := &clip{recording: recording{Phase: "retry", Kills: []replay.Kill{k}}, Session: "replay_first"}
	a.Clips = []*clip{c}
	if change("youtube", a.connection) != 400 {
		t.Fatal("redirected a pending upload")
	}
	c.Phase = "failed"
	if change("youtube", a.connection) != 200 || c.Session != "" || c.Phase != "choose" || !strings.Contains(c.Error, "Cloudinary") || a.UseCloudinary {
		t.Fatal("lost review after destination change")
	}
	if change("cloudinary", a.connection) != 200 || !a.UseCloudinary || pings != 2 {
		t.Fatal("could not reuse saved account")
	}
	a.Google = youtube{}
	a.Live = false
	if request(a, "POST", "/mode", map[string]bool{"Live": true}).Code != 200 ||
		request(a, "POST", "/auto-post", map[string]any{"AutoPost": true, "AutoKills": true, "AutoAssists": false, "Confirmed": true, "Connection": a.connection}).Code != 200 {
		t.Fatal("Cloudinary sharing required Google")
	}
}

func cloudLink(id string) string {
	return "https://res.cloudinary.com/test-cloud/video/upload/v123/" + id + ".mp4"
}

func cloudVideoHeader(t *testing.T, r *http.Request, link string) *http.Response {
	t.Helper()
	if r.Method != "GET" || r.URL.String() != link || r.Header.Get("Authorization") != "" || r.Header.Get("Range") != "bytes=0-2047" {
		t.Errorf("unexpected Cloudinary playback check: %s %s", r.Method, r.URL)
	}
	res := response(206, "\x00\x00\x00\x20ftypisom")
	res.Header.Set("Content-Type", "video/mp4; codecs=avc1")
	return res
}

func cloudResult(id string, size int) string {
	return fmt.Sprintf(`{"secure_url":%q,"resource_type":"video","type":"upload","format":"mp4","version":123,"public_id":%q,"bytes":%d}`, cloudLink(id), id, size)
}

// Inspect the real SDK's multipart request without opening a network connection.
func readCloudUpload(t *testing.T, r *http.Request) (string, []byte) {
	t.Helper()
	if r.Method != "POST" || r.URL.String() != "https://api.cloudinary.com/v1_1/test-cloud/auto/upload" {
		t.Fatal("unexpected upload", r.Method, r.URL.Path)
	}
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		t.Fatal(err)
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	id := r.FormValue("public_id")
	if err != nil || len(data) == 0 || !strings.HasPrefix(id, "replay_") || len(r.FormValue("signature")) != 64 || r.FormValue("timestamp") == "" ||
		r.FormValue("api_key") != testCloud.Key || r.FormValue("overwrite") != "false" || strings.Contains(fmt.Sprint(r.Form), testCloud.Secret) ||
		!strings.Contains(r.FormValue("context"), "killboard=https://killboard-1.com/eu/event/475299809") {
		t.Fatal("missing or unsafe signed video fields", err)
	}
	return id, data
}

func checkCloudinaryGallery(t *testing.T, r *http.Request, link string, thread bool) {
	t.Helper()
	flags := 32768
	reference := `"message_reference":{"message_id":"1234","fail_if_not_exists":true},`
	if thread {
		flags |= 4096
		reference = ""
	}
	expected := fmt.Sprintf(`{
		%s"flags":%d,"nonce":"clip-1234","enforce_nonce":true,
		"allowed_mentions":{"parse":[],"replied_user":false},
		"components":[{"type":12,"items":[{"media":{"url":%q},"description":"Albion Online replay"}]}]
	}`, reference, flags, link)
	var got, want map[string]any
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected Discord gallery: %+v, want %s", got, expected)
	}
}

func TestCloudinaryFullReplayAndDiscordRetry(t *testing.T) {
	a := testPostApp()
	a.UseCloudinary, a.Cloud, a.Google = true, testCloud, youtube{}
	a.Settings.Folder = t.TempDir()
	path := movie(t, a.Settings.Folder, "Full replay.mp4")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a.scan(endTime.Add(time.Minute))
	c := a.Clips[0]
	a.setAutoPost(true, false, true, endTime.Add(-time.Minute))
	a.match(endTime.Add(settle), []replay.Kill{testPostEvent("Assist")})
	if !c.Automatic || c.trimmed() {
		t.Fatal("assist not queued")
	}
	var link string
	uploads, posts := 0, 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "res.cloudinary.com" {
			return cloudVideoHeader(t, r, link)
		}
		switch r.Method + " " + r.Host + r.URL.Path {
		case "GET discord.com/api/v10/channels/44/messages/1234":
			return response(200, sampleMessage)
		case "POST api.cloudinary.com/v1_1/test-cloud/auto/upload":
			id, data := readCloudUpload(t, r)
			if !bytes.Equal(data, original) || !strings.Contains(r.FormValue("context"), `caption=Albion Online \| Kahuna vs Enemy`) {
				t.Fatal("incorrect full file or caption")
			}
			link = cloudLink(id)
			uploads++
			return response(200, cloudResult(id, len(data)))
		case "POST discord.com/api/v10/channels/44/messages":
			checkCloudinaryGallery(t, r, link, false)
			posts++
			return response(503, "")
		case "GET discord.com/api/v10/channels/44/messages":
			return response(200, "["+cloudGalleryPost(link, false, true)+"]")
		}
		t.Fatal(r.Method, r.URL)
		return nil
	})
	a.publishNext(t.Context())
	if c.Phase != "retry" || link == "" || c.Video != link || c.Session != "" {
		t.Fatal(c.Phase, c.Error)
	}
	c.RetryAt = time.Time{}
	a.publishNext(t.Context())
	if c.Phase != "shared" || uploads != 1 || posts != 1 || !strings.Contains(request(a, "GET", "/status", nil).Body.String(), `"VideoURL":"`+link+`"`) {
		t.Fatal("duplicate upload or post", c.Phase, uploads, posts)
	}
}

func TestCloudinarySizeBeyondTwoPartsReturnsToReview(t *testing.T) {
	a := testPostApp()
	a.UseCloudinary, a.Cloud, a.Settings.Folder = true, testCloud, t.TempDir()
	path := movie(t, a.Settings.Folder, "limit.mp4")
	a.scan(endTime.Add(time.Minute))
	c := a.Clips[0]
	size := c.Size
	c.Size = 2*cloudLimit + 1
	a.setAutoPost(true, true, false, endTime.Add(-time.Minute))
	k := testPostEvent("Kill")
	a.match(endTime.Add(settle), []replay.Kill{k})
	if c.Phase != "choose" || c.Error != errCloudSize.Error() || c.Automatic || c.Cut != nil {
		t.Fatal("oversize auto-post was approved")
	}
	full := &cut{EndMS: c.Duration.Milliseconds()}
	if a.choose(c.ID, k.ID, full, "Large") != errCloudSize {
		t.Fatal("oversize manual upload")
	}
	if _, err := a.uploadCloudinary(t.Context(), testCloud, c, nil, c.Size, ""); !errors.Is(err, errCloudSize) || c.Session != "" {
		t.Fatal("actual file size not checked")
	}
	if err := a.choose(c.ID, k.ID, &cut{5000, 15000}, "Short"); err != nil {
		t.Fatal("could not trim", err)
	}
	for _, bytes := range []int64{cloudLimit, cloudLimit + 1, 2 * cloudLimit} {
		c.Phase, c.Size = "choose", bytes
		if err := a.choose(c.ID, k.ID, full, "Full replay"); err != nil {
			t.Fatal("manual share blocked at", bytes, err)
		}
	}
	c.Size = size
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "discord.com" && r.Method == "GET" {
			return response(200, sampleMessage)
		}
		readCloudUpload(t, r)
		return response(413, "private-secret")
	})
	a.publishNext(t.Context())
	if c.Phase != "choose" || c.Error != errCloudSize.Error() || c.Session != "" {
		t.Fatal("cannot recut rejected file", c.Phase, c.Error)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestCloudinaryRejectsWrongDeliveryLink(t *testing.T) {
	a := testPostApp()
	c := &clip{recording: recording{Kills: []replay.Kill{testPostEvent("Kill")}}}
	c.Kills[0].Title = "A replay"
	mockHTTP(t, func(r *http.Request) *http.Response {
		id, data := readCloudUpload(t, r)
		return response(200, strings.Replace(cloudResult(id, len(data)), "res.cloudinary.com/", "res.cloudinary.com@elsewhere.invalid/", 1))
	})
	a.startCloudUpload(c, "", nil)
	link, err := testCloud.uploadFile(t.Context(), c, strings.NewReader("sample"), 6, 0, func(int64) {})
	if link != "" || err != errCloudResponse {
		t.Fatal("untrusted URL reached Discord")
	}
}

func TestCloudinaryThreadWithExistingVideo(t *testing.T) {
	a := testPostApp()
	video := cloudLink("replay_thread")
	c := &discordPost{Videos: []string{video}, PostAsThread: true}
	thread := replayThread{ID: "1234", OwnerID: "99"}
	posted := cloudGalleryPost(video, true, true)
	posts := 0
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host != "discord.com" || r.URL.Path != "/api/v10/channels/1234/messages" {
			t.Fatal("wrong thread")
		}
		if r.Method == "GET" {
			return response(200, "["+posted+"]")
		}
		checkCloudinaryGallery(t, r, video, true)
		posts++
		return response(200, posted)
	})
	for _, resume := range []bool{false, true} {
		if err := a.Settings.postInThread(t.Context(), thread, c, resume); err != nil {
			t.Fatal(err)
		}
	}
	posted = strings.Replace(threadVideo, "https://youtu.be/abc123xyz00", video, 1)
	if err := a.Settings.postInThread(t.Context(), thread, c, true); err != nil {
		t.Fatal("did not recognize the original plain link", err)
	}
	if posts != 1 {
		t.Fatal("duplicate thread post")
	}
}

func TestRejectOtherDiscordGalleries(t *testing.T) {
	video := cloudLink("replay_thread")
	item := fmt.Sprintf(`{"media":{"url":%q}}`, video)
	gallery := `{"type":12,"items":[` + item + `]}`
	for _, components := range []string{
		strings.Replace(gallery, "replay_thread", "another", 1),
		strings.Replace(gallery, `"type":12`, `"type":17`, 1),
		strings.Replace(gallery, item, item+","+item, 1),
		gallery + `,{"type":10,"content":"discussion"}`,
		`{"type":12,"items":[]}`,
	} {
		var m message
		if err := json.Unmarshal([]byte(`{"flags":32768,"components":[`+components+`]}`), &m); err != nil {
			t.Fatal(err)
		}
		if m.matchesReplay([]string{video}) {
			t.Fatal("unexpected gallery matched this replay", components)
		}
	}
}

func TestCloudinaryTrimSurvivesRetry(t *testing.T) {
	a := testPostApp()
	a.UseCloudinary, a.Cloud, a.trimDir, a.Settings.Folder = true, testCloud, t.TempDir(), t.TempDir()
	path := filepath.Join(a.Settings.Folder, "synthetic.mp4")
	if out, err := exec.Command("ffmpeg.exe", "-nostdin", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=30", "-t", "3", "-c:v", "libx264", path).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a.scan(time.Now().Add(time.Minute))
	c := a.Clips[0]
	k := testPostEvent("Kill")
	k.Time = c.End.Add(-1500 * time.Millisecond)
	a.match(c.End.Add(settle), []replay.Kill{k})
	if err := a.choose(c.ID, k.ID, &cut{1000, 2000}, "Лут | Loot = 300k"); err != nil {
		t.Fatal(err)
	}
	var first []byte
	var asset string
	mockHTTP(t, func(r *http.Request) *http.Response {
		if r.Host == "res.cloudinary.com" {
			return cloudVideoHeader(t, r, cloudLink(asset))
		}
		if r.Host == "discord.com" {
			if r.Method == "GET" {
				return response(200, sampleMessage)
			}
			return response(200, cloudGalleryPost(cloudLink(asset), false, true))
		}
		id, data := readCloudUpload(t, r)
		duration, err := replay.Duration(bytes.NewReader(data), int64(len(data)))
		if err != nil || (duration-time.Second).Abs() > 100*time.Millisecond || bytes.Equal(data, source) || !strings.Contains(r.FormValue("context"), `Лут \| Loot \= 300k`) {
			t.Fatal("wrong trim or caption", duration, err)
		}
		if first == nil {
			first, asset = data, id
			return response(503, `{"error":{"message":"private-secret"}}`)
		}
		if asset != id || !bytes.Equal(first, data) {
			t.Fatal("retried with different asset or bytes")
		}
		return response(200, cloudResult(id, len(data)))
	})
	a.publishNext(t.Context())
	if c.Phase != "retry" || c.Session == "" || c.UploadHash == "" || strings.Contains(c.Error, "private-") {
		t.Fatal(c.Phase, c.Error)
	}
	c.RetryAt = time.Time{}
	t.Setenv("PATH", t.TempDir())
	a.publishNext(t.Context())
	if c.Phase != "shared" || c.Video != cloudLink(asset) {
		t.Fatal(c.Phase, c.Error)
	}
	if _, err := os.Stat(filepath.Join(a.trimDir, c.ID+".mp4")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("temporary trim left behind")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, source) {
		t.Fatal("original changed")
	}
}
