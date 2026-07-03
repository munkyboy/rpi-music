package main

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/tarm/serial"
)

type Amp struct {
	*serial.Port
	mutex sync.Mutex
}

type AmpOffError struct{}

func (m *AmpOffError) Error() string {
	return "amp is off"
}

// real max is 38 but we don't want to blow speakers
const MaxVolume uint = 38

func NewAmp(d *serial.Port) *Amp {
	return &Amp{d, sync.Mutex{}}
}

func (amp *Amp) GetVolume(zone uint) (uint, error) {
	if v, err := amp.sendSingleZoneInquiry(fmt.Sprintf("?%dVO\r", zone)); err != nil {
		return 0, err
	} else {
		return uint(v), nil
	}
}

func (amp *Amp) SetVolume(zone uint, volume uint) error {
	if volume > MaxVolume {
		return fmt.Errorf("volume must be 0 - %d", MaxVolume)
	}
	if err := amp.sendCommand(fmt.Sprintf("<%dVO%02d\r", zone, volume)); err != nil {
		return err
	}
	return nil
}

func (amp *Amp) GetSource(zone uint) (uint, error) {
	if v, err := amp.sendSingleZoneInquiry(fmt.Sprintf("?%dCH\r", zone)); err != nil {
		return 0, err
	} else {
		return uint(v), nil
	}
}

func (amp *Amp) SetSource(zone uint, source uint) error {
	if source < 1 || source > 6 {
		return fmt.Errorf("source must be between 1 and 6")
	}
	if err := amp.sendCommand(fmt.Sprintf("<%dCH%02d\r", zone, source)); err != nil {
		return err
	}
	return nil
}

func (amp *Amp) GetPower(zone uint) (bool, error) {
	if v, err := amp.sendSingleZoneInquiry(fmt.Sprintf("?%dPR\r", zone)); err != nil {
		return false, err
	} else if v == 0 {
		return false, nil
	} else {
		return true, nil
	}
}

func (amp *Amp) SetPower(zone uint, power bool) error {
	value := "00"
	if power {
		value = "01"
	}
	if err := amp.sendCommand(fmt.Sprintf("<%dPR%s\r", zone, value)); err != nil {
		return err
	}
	return nil
}

func (amp *Amp) sendCommand(cmd string) error {
	amp.mutex.Lock()
	defer amp.mutex.Unlock()
	amp.Flush()
	if _, err := amp.Write([]byte(cmd)); err != nil {
		return err
	} else if _, err := amp.readReply(nil); err != nil {
		return err
	}
	return nil
}

func (amp *Amp) sendSingleZoneInquiry(cmd string) (int, error) {
	amp.mutex.Lock()
	defer amp.mutex.Unlock()
	amp.Flush()
	if _, err := amp.Write([]byte(cmd)); err != nil {
		return 0, err
	} else if r, err := amp.readReply(singleZoneReplyFormat); err != nil {
		return 0, err
	} else if v, err := parseSingleZoneReply(r); err != nil {
		return 0, err
	} else {
		return v, nil
	}
}

var errorPattern *regexp.Regexp = regexp.MustCompile(`Command Error`)

// A full inquiry exchange on the wire echoes the command, then emits one
// `#`-prefixed data record per matched zone, then a trailing prompt, e.g.:
//
//	?10CH\r\n#>11CH01\r\r\n#>12CH01\r\r\n...#>16CH01\r\r\n#>
//	└─ echo ──┘└─ record ───┘└─ record ───┘         └ prompt
//
// Note the `#` prefixes each data line rather than only terminating the reply,
// so it can't be used as an unambiguous end marker. Instead readReply stops as
// soon as `done` matches a complete data record in the accumulated bytes; the
// matched submatch(es) are the reply. Set commands emit no data record, so
// they pass done == nil and read until the serial read timeout (io.EOF)
// drains the echo. Stopping at the first complete record avoids waiting out
// the read timeout on every inquiry.
func (amp *Amp) readReply(done *regexp.Regexp) (reply string, err error) {
	var raw strings.Builder
	buf := make([]byte, 64)
	for {
		n, rerr := amp.Read(buf)
		if n > 0 {
			raw.Write(buf[:n])
			if done != nil {
				if m := done.FindStringSubmatch(raw.String()); m != nil {
					return m[0], nil
				}
			}
		}
		if rerr != nil {
			// io.EOF from a read timeout with no data means the amp never
			// responded, which it does when powered off.
			if rerr == io.EOF {
				break
			}
			return "", rerr
		}
	}

	exchange := raw.String()
	// When the amp is off our serial library times out and we read nothing.
	if len(exchange) == 0 {
		return "", new(AmpOffError)
	}
	if errorPattern.MatchString(exchange) {
		return "", fmt.Errorf("Command Error")
	}
	return exchange, nil
}

// singleZoneReplyFormat matches one data record anywhere in the stream; the
// leading `#` prompt is optional so it matches whether or not the prompt byte
// has arrived yet.
var singleZoneReplyFormat *regexp.Regexp = regexp.MustCompile(`#?>\d{2}\w{2}(\d{2})\r`)

func parseSingleZoneReply(b string) (int, error) {
	matches := singleZoneReplyFormat.FindStringSubmatch(b)
	if matches == nil {
		return 0, fmt.Errorf("unknown reply format: %q", b)
	}
	v, err := strconv.Atoi(matches[1])
	if err != nil {
		return 0, err
	}
	return v, nil
}
