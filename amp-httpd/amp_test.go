package main

import "testing"

// A full-status record is `>xxaabbccddeeffgghhiijj\r` with fields in order:
// zone, PA, power, mute, DT, volume, treble, bass, balance, source, keypad.
// These samples set distinct values per field so a mis-ordered capture would
// surface as a wrong result rather than a coincidental match.
//
//	zone 11: power on,  volume 20, source 03
//	zone 12: power off, volume 05, source 01
const (
	zone11Record = ">1100010000200707100301\r"
	zone12Record = ">1201000100050707100101\r"
)

// wrapReply mimics the on-wire framing: each record is `#`-prefixed and the
// amp appends CR/LF noise plus a trailing prompt.
func wrapReply(records ...string) string {
	s := "?10\r\n"
	for _, r := range records {
		s += "#" + r + "\r\n"
	}
	return s + "#>"
}

func TestParseFullStatusReplies(t *testing.T) {
	reply := wrapReply(zone11Record, zone12Record)
	got, err := parseFullStatusReplies(reply)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d zones, want 2: %#v", len(got), got)
	}

	want := map[uint]zoneState{
		11: {power: true, volume: 20, source: 3},
		12: {power: false, volume: 5, source: 1},
	}
	for zone, w := range want {
		g, ok := got[zone]
		if !ok {
			t.Errorf("zone %d missing from result", zone)
			continue
		}
		if g != w {
			t.Errorf("zone %d = %+v, want %+v", zone, g, w)
		}
	}
}

func TestParseFullStatusRepliesSingleRecord(t *testing.T) {
	got, err := parseFullStatusReplies(wrapReply(zone11Record))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s := got[11]; s.volume != 20 || s.source != 3 || !s.power {
		t.Errorf("zone 11 = %+v, want power on/vol 20/src 3", s)
	}
}

func TestParseFullStatusRepliesRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "?10\r\n#>", "nonsense", "#>11XX\r"} {
		if _, err := parseFullStatusReplies(in); err == nil {
			t.Errorf("parseFullStatusReplies(%q) = nil error, want error", in)
		}
	}
}

func TestFullStatusFormatIgnoresCommandEcho(t *testing.T) {
	// The leading `?10\r` echo must not be parsed as a record.
	got, err := parseFullStatusReplies(wrapReply(zone11Record))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := got[10]; ok {
		t.Errorf("command echo was parsed as a zone-10 record: %#v", got)
	}
}

func TestSetReplyFormat(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{">11VO20\r", true},           // set confirmation
		{"#>11VO20\r", true},          // with prompt prefix
		{"<11VO20\r", false},          // echoed command, must not match
		{"<11VO20\r>11VO20\r", true},  // echo followed by confirmation
		{">11VO20", false},            // no terminator yet
		{"garbage", false},
	}
	for _, c := range cases {
		if got := setReplyFormat.MatchString(c.in); got != c.want {
			t.Errorf("setReplyFormat.MatchString(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestMinZone(t *testing.T) {
	if _, ok := minZone(map[uint]zoneState{}); ok {
		t.Error("minZone(empty) reported found=true")
	}
	got, ok := minZone(map[uint]zoneState{14: {}, 11: {}, 13: {}})
	if !ok || got != 11 {
		t.Errorf("minZone = %d, %v; want 11, true", got, ok)
	}
}

func TestAtoiFields(t *testing.T) {
	got, err := atoiFields("00", "38", "06")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []uint{0, 38, 6}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("field %d = %d, want %d", i, got[i], want[i])
		}
	}
	if _, err := atoiFields("0x"); err == nil {
		t.Error("atoiFields(\"0x\") = nil error, want error")
	}
}

func TestSetVolumeRejectsOutOfRange(t *testing.T) {
	// A guard failure returns before any serial I/O, so a zero-value Amp is safe.
	amp := &Amp{}
	if err := amp.SetVolume(11, MaxVolume+1); err == nil {
		t.Errorf("SetVolume(11, %d) = nil error, want error", MaxVolume+1)
	}
}

func TestSetSourceRejectsOutOfRange(t *testing.T) {
	amp := &Amp{}
	for _, src := range []uint{0, 7} {
		if err := amp.SetSource(11, src); err == nil {
			t.Errorf("SetSource(11, %d) = nil error, want error", src)
		}
	}
}
