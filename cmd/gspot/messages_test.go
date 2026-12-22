package main

import (
	"encoding/json"
	"strings"
	"testing"

	"gspot/internal/replay"
)

func TestLanguageAffectsDisplayOnly(t *testing.T) {
	a := testPostApp()
	a.Language = "en"
	a.capture.Result = "Replay found · Open dashboard.mp4"
	a.capture.Warning = "Test only. No replay requested."
	c := waiting("saved")
	c.Name = "Open dashboard.mp4"
	c.Phase, c.Error = "failed", "start upload: YouTube says this channel has reached its daily upload limit"
	k := testPostEvent("Kill")
	k.Title = "English video title | 300k silver"
	c.Kills = []replay.Kill{k}
	a.Clips = []*clip{c}
	lang := func(code string) int {
		return request(a, "POST", "/language", map[string]string{"language": code}).Code
	}
	if lang("ru") != 200 || lang("de") != 400 || a.language() != "ru" {
		t.Fatal("language change or validation failed")
	}
	var view struct {
		Clips    []recording
		Capture  captureStatus
		Language string
	}
	status := func() {
		t.Helper()
		w := request(a, "GET", "/status", nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || len(view.Clips) != 1 {
			t.Fatal("dashboard unavailable")
		}
	}
	status()
	if view.Language != "ru" || !strings.Contains(view.Clips[0].Error, "суточный лимит") || view.Capture.Result != "Запись найдена · Open dashboard.mp4" || !strings.Contains(view.Capture.Warning, "Режим тестирования") {
		t.Fatal("missing translation", view)
	}
	if view.Clips[0].Name != c.Name || view.Clips[0].Kills[0].Title != k.Title || view.Clips[0].Kills[0].Role != "Kill" || !strings.HasPrefix(c.Error, "start upload") {
		t.Fatal("language modified video or clip data")
	}
	w := request(a, "POST", "/auto-post", map[string]bool{})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "настройки автопубликации") {
		t.Fatal("untranslated error", w.Body)
	}
	if lang("en") != 200 {
		t.Fatal("cannot restore English")
	}
	status()
	if view.Language != "en" || view.Clips[0].Error != c.Error || view.Capture != a.capture || uiMessage("en", "Open dashboard") != "Open dashboard" {
		t.Fatal("did not restore English", view)
	}
}
