package replay

import (
	"math"
	"slices"
	"strings"
	"time"
)

type Player struct {
	Name             string
	AverageItemPower float64
}

type Event struct {
	EventID             int64
	TimeStamp           time.Time
	Type                string
	Killer              Player
	Victim              Player
	Participants        []Player
	TotalVictimKillFame int64
	CardSilver          int64 `json:"-"` // Read from the matching Discord card, never from kill fame.
}

type Kill struct {
	ID                 int64
	Message            string
	Time               time.Time
	Killer             string
	Victim             string
	Role               string
	KillerIP, VictimIP int
	Silver             int64
	Title              string `json:",omitempty"`
	MultipleCards      bool   `json:",omitempty"`
}

func (e Event) ForPlayer(name, message string) (Kill, bool) {
	k := Kill{
		ID: e.EventID, Message: message, Time: e.TimeStamp, Killer: e.Killer.Name, Victim: e.Victim.Name,
		KillerIP: int(math.Round(e.Killer.AverageItemPower)), VictimIP: int(math.Round(e.Victim.AverageItemPower)),
		Silver: e.CardSilver,
	}
	switch {
	case e.Type != "KILL" || strings.EqualFold(name, e.Victim.Name):
		return Kill{}, false
	case strings.EqualFold(name, e.Killer.Name):
		k.Role = "Kill"
	case slices.ContainsFunc(e.Participants, func(p Player) bool { return strings.EqualFold(p.Name, name) }):
		k.Role = "Assist"
	default:
		return Kill{}, false
	}
	return k, true
}

func (k Kill) InClip(end time.Time, duration time.Duration) bool {
	return !k.Time.Before(end.Add(-duration)) && !k.Time.After(end)
}
