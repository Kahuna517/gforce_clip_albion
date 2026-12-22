package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gspot/internal/replay"
)

func TestKillBoardSilverRows(t *testing.T) {
	for _, row := range []struct {
		text         string
		fame, silver int64
	}{
		{"29,994\n310,581", 29994, 310581},
		{"68,112\n513,616", 68112, 513616},
		{"286,497\n3,225, 149", 286497, 3225149},
		{"29,994\n310,581", 123, 0},
		{"310,581\n29,994", 29994, 0},
		{"29,994\n31O,581", 29994, 0},
		{"29,994\n310,58", 29994, 0},
		{"29,994\n310,581\n295,000", 29994, 0},
		{"29,994", 29994, 0},
	} {
		if got := parseCardRows(row.text, row.fame); got != row.silver {
			t.Errorf("%q with fame %d gave %d, want %d", row.text, row.fame, got, row.silver)
		}
	}
}

func TestShortSilver(t *testing.T) {
	for _, tc := range []struct {
		amount int64
		want   string
	}{
		{975, "975"},
		{1_000, "1k"},
		{24_999, "25k"},
		{25_000, "50k"},
		{310_581, "300k"},
		{324_999, "300k"},
		{325_000, "350k"},
		{974_999, "950k"},
		{975_000, "1m"},
		{1_160_696, "1.15m"},
		{1_174_999, "1.15m"},
		{1_175_000, "1.2m"},
		{1_990_000, "2m"},
		{999_999_999, "1b"},
		{1_160_000_000, "1.15b"},
	} {
		if got := shortSilver(tc.amount); got != tc.want {
			t.Errorf("shortSilver(%d) = %q, want %q", tc.amount, got, tc.want)
		}
	}
}

func TestTitleUsesKillerAndVictimWithCardSilver(t *testing.T) {
	const event = `{"EventId":475706819,"Type":"KILL","TotalVictimKillFame":29994,"Killer":{"Name":"Kahuna","AverageItemPower":1350.33923},"Victim":{"Name":"drycha","AverageItemPower":1116.17419},"Participants":[{"Name":"Other","AverageItemPower":700}]}`
	var e replay.Event
	if err := json.Unmarshal([]byte(event), &e); err != nil {
		t.Fatal(err)
	}
	e.CardSilver = parseCardRows("29,994\n310,581", e.TotalVictimKillFame)
	const want = "Albion Online | Kahuna vs drycha | IP 1350 vs 1116 | 300k silver"
	for _, name := range []string{"Kahuna", "Other"} {
		k, ok := e.ForPlayer(name, "card")
		if !ok || suggestedTitle(k) != want {
			t.Fatal(name, k, suggestedTitle(k))
		}
	}
	e.Victim.Name, e.Victim.AverageItemPower, e.CardSilver = "HawkeyeSolos", 1405.625, 3225149
	k, _ := e.ForPlayer("Kahuna", "card")
	if got := suggestedTitle(k); got != "Albion Online | Kahuna vs HawkeyeSolos | IP 1350 vs 1406 | 3.25m silver" {
		t.Fatal(got)
	}
	k.Victim, k.VictimIP, k.Silver = "Raphael17", 1398, 1_160_696
	if got := suggestedTitle(k); got != "Albion Online | Kahuna vs Raphael17 | IP 1350 vs 1398 | 1.15m silver" {
		t.Fatal(got)
	}
	k.Silver = 0
	if got := suggestedTitle(k); got != "Albion Online | Kahuna vs Raphael17 | IP 1350 vs 1398" {
		t.Fatal("invented a price", got)
	}
}

func TestUntrustedImagesAndUnavailableSilver(t *testing.T) {
	const imageURL = "https://cdn.discordapp.com/attachments/11/22/475299809_card.jpg"
	var calls int
	mockHTTP(t, func(r *http.Request) *http.Response {
		calls++
		if r.Method != "GET" || r.URL.String() != imageURL || r.Header.Get("Authorization") != "" {
			t.Fatal("invalid image request or bot token leak")
		}
		return response(200, "invalid JPEG")
	})
	for _, link := range []string{
		"https://example.org/attachments/11/22/475299809_card.jpg",
		"https://cdn.discordapp.com/attachments/11/22/123_card.jpg",
		"http://cdn.discordapp.com/attachments/11/22/475299809_card.jpg",
		imageURL,
	} {
		var m message
		if err := json.Unmarshal([]byte(sampleMessage), &m); err != nil {
			t.Fatal(err)
		}
		m.Embeds[0].Image.URL = link
		m.Embeds[1].Image.URL = imageURL
		if got := cardSilver(t.Context(), m, 475299809, 323756); got != 0 {
			t.Fatal("unreadable image produced a price", got)
		}
	}
	if calls != 1 {
		t.Fatal("unexpected CDN requests", calls)
	}
}

func TestReviewValidatesAndLocksUploadTitle(t *testing.T) {
	c := waiting("first")
	s := state{Live: true, Clips: []*clip{c}}
	k := replay.Kill{ID: 1, Time: endTime, Killer: "Kahuna", Victim: "drycha", KillerIP: 1350, VictimIP: 1116, Silver: 310581}
	s.match(endTime.Add(settle), []replay.Kill{k})
	part := &cut{10000, 20000}
	for _, bad := range []string{"", " ", "line\nbreak", "<bad>", strings.Repeat("x", 101)} {
		if s.choose(c.ID, 1, part, bad) == nil || c.Phase != "choose" || c.Kills[0].Title != suggestedTitle(k) {
			t.Fatal("bad title committed", bad)
		}
	}
	title := suggestedTitle(k) + " | Solo"
	if err := s.choose(c.ID, 1, part, title); err != nil {
		t.Fatal(err)
	}
	c.Phase = "failed"
	if err := s.choose(c.ID, 1, nil, "different"); err != nil || c.Kills[0].Title != title {
		t.Fatal("retry changed title", err)
	}
	if err := checkTitle(strings.Repeat("界", 100)); err != nil {
		t.Fatal(err)
	}
}

func TestExistingReviewGetsTitleWithoutChangingPostedVideos(t *testing.T) {
	original := replay.Kill{ID: 1, Killer: "Kahuna", Victim: "drycha"}
	held, posted := waiting("unpublished"), waiting("published")
	held.Phase, held.Kills = "choose", []replay.Kill{original}
	posted.Phase, posted.Kills, posted.Video = "shared", []replay.Kill{original}, "saved"
	a := app{state: state{Clips: []*clip{held, posted}}}
	if !a.restoreReviews(false) || held.Kills[0].Title != "Albion Online | Kahuna vs drycha" || posted.Kills[0].Title != "" {
		t.Fatal("wrong title migration")
	}
	if a.restoreReviews(false) {
		t.Fatal("rewrote already restored titles")
	}
}
