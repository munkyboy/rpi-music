package main

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tarm/serial"
)

// cacheTTL bounds how stale a cached amp reading may be. HomeKit is the only
// thing that changes this amp, so state only drifts via our own Set* calls
// (which invalidate the cache immediately). The TTL is a safety net that lets
// any out-of-band change reconcile on its own within this window.
const cacheTTL = 5 * time.Second

// zoneState is the cached view of a single zone.
type zoneState struct {
	power  bool
	volume uint
	source uint
}

type Amp struct {
	*serial.Port
	mutex sync.Mutex

	// Cache of all-zone state, guarded by mutex. cacheTime is the moment it was
	// last populated; a zero value means stale. ampOff records that the last
	// refresh found the amp powered off, so bursts don't each re-probe it.
	cache     map[uint]zoneState
	cacheTime time.Time
	ampOff    bool
}

type AmpOffError struct{}

func (m *AmpOffError) Error() string {
	return "amp is off"
}

// real max is 38 but we don't want to blow speakers
const MaxVolume uint = 38

func NewAmp(d *serial.Port) *Amp {
	return &Amp{Port: d}
}

func (amp *Amp) GetVolume(zone uint) (uint, error) {
	s, err := amp.getState(zone)
	if err != nil {
		return 0, err
	}
	return s.volume, nil
}

func (amp *Amp) SetVolume(zone uint, volume uint) error {
	if volume > MaxVolume {
		return fmt.Errorf("volume must be 0 - %d", MaxVolume)
	}
	return amp.sendCommand(fmt.Sprintf("<%dVO%02d\r", zone, volume))
}

func (amp *Amp) GetSource(zone uint) (uint, error) {
	s, err := amp.getState(zone)
	if err != nil {
		return 0, err
	}
	return s.source, nil
}

func (amp *Amp) SetSource(zone uint, source uint) error {
	if source < 1 || source > 6 {
		return fmt.Errorf("source must be between 1 and 6")
	}
	return amp.sendCommand(fmt.Sprintf("<%dCH%02d\r", zone, source))
}

func (amp *Amp) GetPower(zone uint) (bool, error) {
	s, err := amp.getState(zone)
	if err != nil {
		return false, err
	}
	return s.power, nil
}

func (amp *Amp) SetPower(zone uint, power bool) error {
	value := "00"
	if power {
		value = "01"
	}
	return amp.sendCommand(fmt.Sprintf("<%dPR%s\r", zone, value))
}

// InvalidateCache marks the cached state stale so the next read re-queries the
// amp over the serial port. Used after toggling amp power out-of-band (via the
// external `amp` helper) so the cache doesn't keep reporting the old state.
func (amp *Amp) InvalidateCache() {
	amp.mutex.Lock()
	defer amp.mutex.Unlock()
	amp.cacheTime = time.Time{}
}

// getState returns a zone's cached state, refreshing the whole-amp cache first
// if it is stale. Because the refresh happens under the mutex, a burst of
// concurrent reads collapses to a single serial round-trip: the first caller
// refreshes and the rest find the cache fresh.
func (amp *Amp) getState(zone uint) (zoneState, error) {
	amp.mutex.Lock()
	defer amp.mutex.Unlock()
	if err := amp.ensureFresh(); err != nil {
		return zoneState{}, err
	}
	if amp.ampOff {
		return zoneState{}, new(AmpOffError)
	}
	s, ok := amp.cache[zone]
	if !ok {
		return zoneState{}, fmt.Errorf("no state for zone %d", zone)
	}
	return s, nil
}

// ensureFresh repopulates the cache if it is older than cacheTTL. Caller must
// hold amp.mutex.
func (amp *Amp) ensureFresh() error {
	if !amp.cacheTime.IsZero() && time.Since(amp.cacheTime) < cacheTTL {
		return nil
	}
	return amp.refresh()
}

// refresh rebuilds the cache from a single "full status" inquiry. Per the
// protocol, `?xx\r` where xx is a unit's all-zones code (10/20/30) returns one
// combined record per zone carrying every attribute, so one serial round-trip
// captures power, volume, and source for all six zones. Caller must hold
// amp.mutex.
func (amp *Amp) refresh() error {
	// A full-status reply has one record per zone with no single end marker, so
	// read until the timeout drains them all.
	reply, err := amp.exchange("?10\r", nil)
	if _, off := err.(*AmpOffError); off {
		// Amp is off: cache that fact so a burst of reads probes it only once.
		amp.cache = nil
		amp.ampOff = true
		amp.cacheTime = time.Now()
		return nil
	} else if err != nil {
		return err
	}

	cache, err := parseFullStatusReplies(reply)
	if err != nil {
		return err
	}
	// The unit's "all zones" address (e.g. 10) has no record of its own. Expose
	// the lowest real zone's state under it so callers polling the unit address
	// still get a sensible answer, matching the prior single-inquiry behavior.
	if min, ok := minZone(cache); ok {
		cache[(min/10)*10] = cache[min]
	}

	amp.cache = cache
	amp.ampOff = false
	amp.cacheTime = time.Now()
	return nil
}

func minZone(cache map[uint]zoneState) (uint, bool) {
	min, found := uint(0), false
	for z := range cache {
		if !found || z < min {
			min, found = z, true
		}
	}
	return min, found
}

func (amp *Amp) sendCommand(cmd string) error {
	amp.mutex.Lock()
	defer amp.mutex.Unlock()
	// A set command is confirmed with a single `>xxPPuu\r` echo, so we can stop
	// reading the moment that record arrives rather than waiting out the serial
	// read timeout.
	if _, err := amp.exchange(cmd, setReplyFormat); err != nil {
		return err
	}
	// The write changed amp state, so any cached reading is now stale.
	amp.cacheTime = time.Time{}
	return nil
}

// exchange flushes any stale bytes, writes cmd, and reads the reply. If done is
// non-nil, reading stops as soon as it matches the accumulated bytes; otherwise
// reading continues until the serial read timeout. Caller must hold amp.mutex.
func (amp *Amp) exchange(cmd string, done *regexp.Regexp) (string, error) {
	amp.Flush()
	if _, err := amp.Write([]byte(cmd)); err != nil {
		return "", err
	}
	return amp.readReply(done)
}

var errorPattern *regexp.Regexp = regexp.MustCompile(`Command Error`)

// setReplyFormat matches the single data record the amp echoes to confirm a
// set command (`>xxPPuu\r`). The echoed command begins with `<`, so this only
// matches the confirmation, not the echo.
var setReplyFormat *regexp.Regexp = regexp.MustCompile(`>\d{2}\w{2}\d{2}\r`)

// An inquiry exchange on the wire echoes the command, then emits one
// `#`-prefixed data record per matched zone, then a trailing prompt. A full
// status inquiry (?10\r) looks like:
//
//	?10\r\n#>11000001... \r\r\n#>12000001... \r\r\n ... #>
//	└ echo ┘└──── record ────┘└──── record ────┘      └ prompt
//
// readReply accumulates bytes until either done matches the accumulated reply
// (early exit, used for single-record set confirmations) or the serial read
// timeout fires on the trailing silence (surfaced as io.EOF, used for
// multi-record inquiries that have no single end marker). It then returns
// everything for the caller to parse. When the amp is off it never responds and
// we read nothing, which we report as an AmpOffError.
func (amp *Amp) readReply(done *regexp.Regexp) (string, error) {
	var raw strings.Builder
	buf := make([]byte, 64)
	for {
		n, rerr := amp.Read(buf)
		if n > 0 {
			raw.Write(buf[:n])
			if done != nil && done.MatchString(raw.String()) {
				return raw.String(), nil
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return "", rerr
		}
	}

	exchange := raw.String()
	if len(exchange) == 0 {
		return "", new(AmpOffError)
	}
	if errorPattern.MatchString(exchange) {
		return "", fmt.Errorf("Command Error")
	}
	return exchange, nil
}

// fullStatusFormat matches one full-status data record. Per the protocol the
// record is `>xxaabbccddeeffgghhiijj\r`, i.e. the zone number followed by ten
// two-digit attribute fields:
//
//	xx zone   aa PA      bb power   cc mute   dd DT
//	ee volume ff treble  gg bass    hh balance
//	ii source jj keypad-connect
//
// We only cache the fields we serve (power, volume, source) but capture them by
// position so the layout is checked against the spec. FindAll over a reply
// yields every zone's record.
var fullStatusFormat *regexp.Regexp = regexp.MustCompile(
	`>(?P<zone>\d{2})` +
		`\d{2}` + // PA
		`(?P<power>\d{2})` +
		`\d{2}` + // mute
		`\d{2}` + // DT
		`(?P<volume>\d{2})` +
		`\d{2}` + // treble
		`\d{2}` + // bass
		`\d{2}` + // balance
		`(?P<source>\d{2})` +
		`\d{2}` + // keypad connect
		`\r`)

// parseFullStatusReplies extracts a zone->state map from a full-status reply
// containing one combined record per zone.
func parseFullStatusReplies(s string) (map[uint]zoneState, error) {
	matches := fullStatusFormat.FindAllStringSubmatch(s, -1)
	if matches == nil {
		return nil, fmt.Errorf("unknown reply format: %q", s)
	}
	idx := fullStatusFormat.SubexpIndex
	out := make(map[uint]zoneState, len(matches))
	for _, m := range matches {
		zone, err := atoiFields(m[idx("zone")], m[idx("power")], m[idx("volume")], m[idx("source")])
		if err != nil {
			return nil, err
		}
		out[zone[0]] = zoneState{
			power:  zone[1] != 0,
			volume: zone[2],
			source: zone[3],
		}
	}
	return out, nil
}

// atoiFields parses each decimal field, returning them in order.
func atoiFields(fields ...string) ([]uint, error) {
	out := make([]uint, len(fields))
	for i, f := range fields {
		v, err := strconv.Atoi(f)
		if err != nil {
			return nil, err
		}
		out[i] = uint(v)
	}
	return out, nil
}
