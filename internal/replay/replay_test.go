package replay

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"
	"time"
)

func TestKillAndAssist(t *testing.T) {
	const record = `{"EventId":475299809,"TimeStamp":"2026-12-20T17:09:41.760677100Z","Type":"KILL",
		"Killer":{"Name":"Kahuna"},"Victim":{"Name":"BnKaramT"},
		"Participants":[{"Name":"Kahuna"},{"Name":"DaunVAtake"}],
		"GroupMembers":[{"Name":"Kahuna"},{"Name":"DaunVAtake"},{"Name":"Nearby"}]}`
	var e Event
	if err := json.Unmarshal([]byte(record), &e); err != nil {
		t.Fatal(err)
	}
	for name, role := range map[string]string{
		"Kahuna": "Kill", "DAUNVATAKE": "Assist", "BnKaramT": "", "Nearby": "", "Kahu": "",
	} {
		got, ok := e.ForPlayer(name, "message")
		if ok != (role != "") || got.Role != role {
			t.Errorf("%s matched %+v", name, got)
		}
	}
	e.Participants = nil
	k, ok := e.ForPlayer("kahuna", "message")
	if !ok || k.ID != 475299809 || k.Message != "message" || k.Time.Nanosecond() != 760677100 {
		t.Fatal(k)
	}
	end := time.Date(2026, 12, 20, 19, 9, 50, 0, time.FixedZone("EET", 7200))
	if !k.InClip(end, 20*time.Second) || k.InClip(end, 8*time.Second) || k.InClip(end.Add(5*time.Minute), time.Minute) {
		t.Fatal("wrong timezone, duration or post time")
	}
	if !k.InClip(k.Time, time.Minute) || !k.InClip(k.Time.Add(time.Minute), time.Minute) || k.InClip(k.Time.Add(-1), time.Minute) {
		t.Fatal("wrong clip boundaries")
	}
	e.Type = "OTHER"
	if _, ok := e.ForPlayer("Kahuna", "message"); ok {
		t.Fatal("accepted a non-kill")
	}
}

func box(kind string, data []byte) []byte {
	header := binary.BigEndian.AppendUint32(nil, uint32(len(data)+8))
	return append(append(header, kind...), data...)
}

func TestMP4Headers(t *testing.T) {
	for _, version := range []byte{0, 1} {
		b := make([]byte, 32)
		b[0] = version
		if version == 0 {
			binary.BigEndian.PutUint32(b[12:], 1000)
			binary.BigEndian.PutUint32(b[16:], 20250)
		} else {
			binary.BigEndian.PutUint32(b[20:], 1000)
			binary.BigEndian.PutUint64(b[24:], 20250)
		}
		data := box("mdat", []byte("this is not mvhd"))
		data = append(data, box("moov", append(box("free", nil), box("mvhd", b)...))...)
		d, err := Duration(bytes.NewReader(data), int64(len(data)))
		if err != nil || d != 20250*time.Millisecond {
			t.Fatal(version, d, err)
		}
		for i := range data {
			if _, err := Duration(bytes.NewReader(data[:i]), int64(i)); err == nil {
				t.Fatalf("accepted partial file, version %d, length %d", version, i)
			}
		}
	}
}

func TestMP4ExtendedAndInvalidSizes(t *testing.T) {
	b := make([]byte, 20)
	binary.BigEndian.PutUint32(b[12:], 1)
	binary.BigEndian.PutUint32(b[16:], 5)
	header := binary.BigEndian.AppendUint64([]byte("\x00\x00\x00\x01mdat"), 16)
	moov := box("moov", box("mvhd", b))
	clear(moov[:4])
	data := append(header, moov...)
	if d, err := Duration(bytes.NewReader(data), int64(len(data))); err != nil || d != 5*time.Second {
		t.Fatalf("extended mdat followed by size-zero moov: %v %v", d, err)
	}
	for _, bad := range [][]byte{
		box("moov", box("mvhd", make([]byte, 20))),
		[]byte("\x00\x00\x00\x04mdat"),
		[]byte("\x00\x00\x00\x01mdat\xff\xff\xff\xff\xff\xff\xff\xff"),
	} {
		if _, err := Duration(bytes.NewReader(bad), int64(len(bad))); err == nil {
			t.Fatal("accepted invalid file")
		}
	}
}
