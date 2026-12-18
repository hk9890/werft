package drive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guest/assets"
	"github.com/hk9890/werft/internal/virt"
)

// Linux input key codes.
const (
	keyEnter     = 28
	keyTab       = 15
	keyLeftShift = 42
	keyRightAlt  = 100
	keySpace     = 57
)

// named are the keys that have the same place on every layout.
var named = map[string]uint32{
	"ctrl": 29, "shift": keyLeftShift, "alt": 56, "altgr": keyRightAlt, "super": 125,
	"enter": keyEnter, "esc": 1, "tab": keyTab, "space": keySpace, "backspace": 14, "delete": 111, "insert": 110,
	"up": 103, "down": 108, "left": 105, "right": 106, "home": 102, "end": 107, "pageup": 104, "pagedown": 109,
	"print": 99, "menu": 127,
	"f1": 59, "f2": 60, "f3": 61, "f4": 62, "f5": 63, "f6": 64, "f7": 65, "f8": 66, "f9": 67, "f10": 68, "f11": 87, "f12": 88,
}

// typed are the characters of Type that have a named key.
var typed = map[rune]uint32{'\n': keyEnter, '\t': keyTab, ' ': keySpace}

// keyHold is the pause of QEMU after each key of a chord goes down, and after
// each goes up.
const keyHold = 20 * time.Millisecond

// playTime is a little longer than QEMU plays chord. QEMU queues the chords
// that come meanwhile, and drops keys without an error when its queue is full.
func playTime(chord []uint32) time.Duration {
	return time.Duration(2*len(chord))*keyHold + keyHold/2
}

// Keyboard types on the keyboard of a lease.
type Keyboard struct {
	H      virt.Hypervisor
	Domain string
	// Shell and Addr reach the guest, which knows its keyboard layout.
	Shell guest.Shell
	Addr  guest.Addr
	Sleep func(time.Duration)
}

// Press presses each combination, such as "ctrl+shift+t" or "enter": names of
// named, and characters, joined by "+". A character stands for the key that
// types it on the layout of the guest, with the modifiers it needs.
func (k Keyboard) Press(ctx context.Context, combos []string) error {
	var chars []rune
	for _, combo := range combos {
		for _, part := range parts(combo) {
			if _, ok := named[part]; ok {
				continue
			}
			r := []rune(part)
			if len(r) != 1 {
				return failure.New(failure.Usage, "no key %q in %q; a key is one character or one of %s", part, combo, strings.Join(slices.Sorted(maps.Keys(named)), ", "))
			}
			chars = append(chars, r[0])
		}
	}
	layout, err := k.layout(ctx, chars)
	if err != nil {
		return err
	}
	var chords [][]uint32
	for _, combo := range combos {
		var chord []uint32
		for _, part := range parts(combo) {
			keys := []uint32{named[part]}
			if keys[0] == 0 {
				stroke := layout[[]rune(part)[0]]
				if len(stroke) != 1 {
					return failure.New(failure.Usage, "%q in %q takes two key presses on the keyboard layout of %s, so it cannot be part of a combination", part, combo, k.Domain)
				}
				keys = stroke[0]
			}
			for _, key := range keys {
				if !slices.Contains(chord, key) {
					chord = append(chord, key)
				}
			}
		}
		chords = append(chords, chord)
	}
	return k.send(chords)
}

// parts splits a combination at "+"; a "+" at its end is the plus key, as in
// "ctrl++".
func parts(combo string) []string {
	if rest, ok := strings.CutSuffix(combo, "+"); ok {
		if rest = strings.TrimSuffix(rest, "+"); rest == "" {
			return []string{"+"}
		}
		return append(strings.Split(rest, "+"), "+")
	}
	return strings.Split(combo, "+")
}

// Type types text, a newline as Enter. It sends nothing when a character has
// no key on the layout of the guest.
func (k Keyboard) Type(ctx context.Context, text string) error {
	var chars []rune
	for _, r := range text {
		if _, ok := typed[r]; !ok {
			chars = append(chars, r)
		}
	}
	layout, err := k.layout(ctx, chars)
	if err != nil {
		return err
	}
	var chords [][]uint32
	for _, r := range text {
		if key, ok := typed[r]; ok {
			chords = append(chords, []uint32{key})
			continue
		}
		chords = append(chords, layout[r]...)
	}
	return k.send(chords)
}

func (k Keyboard) send(chords [][]uint32) error {
	for _, chord := range chords {
		if err := k.H.SendKey(k.Domain, chord, keyHold); err != nil {
			return err
		}
		k.Sleep(playTime(chord))
	}
	k.Sleep(Settle)
	return nil
}

// commandNotFound is the exit status of a shell for a program that is not
// installed; keymap.js exits with it too when GTK 4 is missing.
const commandNotFound = 127

// layout is the chords that type each of chars in the desktop session of the
// guest: one chord, or a dead key and Space.
func (k Keyboard) layout(ctx context.Context, chars []rune) (map[rune][][]uint32, error) {
	if len(chars) == 0 {
		return nil, nil
	}
	chars = slices.Compact(slices.Sorted(slices.Values(chars)))
	// Code points, so no argument starts with "-": gjs reads one such as
	// -cde as its own options and aborts.
	points := make([]string, len(chars))
	for i, r := range chars {
		points[i] = strconv.Itoa(int(r))
	}
	var out, stderr bytes.Buffer
	err := k.Shell.Run(ctx, k.Addr, guest.SessionArgv("gjs", "-c", assets.Keymap, strings.Join(points, ",")), nil, &out, &stderr)
	var exit *guest.ExitError
	if errors.As(err, &exit) && exit.Code == guest.NoSession {
		return nil, failure.New(failure.Unsupported, "%s has no desktop session that says which keys type a character; lease with --desktop, or press only named keys, such as enter", k.Domain)
	}
	if exit != nil && exit.Code == commandNotFound {
		return nil, failure.New(failure.Unsupported, "%s has no gjs or no GTK 4, which say which keys type a character; install gjs and GTK 4 in it, or press only named keys, such as enter", k.Domain)
	}
	if err != nil {
		return nil, failure.Wrap(failure.Failed, err, "ask %s for its keyboard layout: %s", k.Domain, strings.TrimSpace(stderr.String()))
	}
	layout, err := parseLayout(&out)
	if err != nil {
		return nil, failure.Wrap(failure.Failed, err, "the keyboard layout of %s", k.Domain)
	}
	for _, r := range chars {
		if len(layout[r]) == 0 {
			return nil, failure.New(failure.Usage, "no key of the keyboard layout of %s types %q; nothing was typed", k.Domain, r)
		}
	}
	return layout, nil
}

// parseLayout reads the output of keymap.js.
func parseLayout(r io.Reader) (map[rune][][]uint32, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	layout := map[rune][][]uint32{}
	for line := range strings.Lines(string(data)) {
		code, keys, _ := strings.Cut(strings.TrimSpace(line), " ")
		char, err := strconv.ParseInt(code, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("unexpected line %q", line)
		}
		plain, dead, _ := strings.Cut(keys, "|")
		if chord := easiest(plain); chord != nil {
			layout[rune(char)] = [][]uint32{chord}
		} else if chord := easiest(dead); chord != nil {
			layout[rune(char)] = [][]uint32{chord, {keySpace}}
		}
	}
	return layout, nil
}

// levels are the modifiers of each shift level of XKB.
var levels = [][]uint32{{}, {keyLeftShift}, {keyRightAlt}, {keyLeftShift, keyRightAlt}}

// maxKey is the last key code of a PC keyboard; a layout also names media
// keys above it, which the virtual keyboard does not have.
const maxKey = 127

// easiest is the chord of keys, entries of keymap.js, with the lowest shift
// level, nil when none is usable. It reads only the first layout of the
// session, the one that is active after the login.
func easiest(keys string) []uint32 {
	best, bestLevel := uint32(0), len(levels)
	for _, entry := range strings.Fields(keys) {
		var code uint32
		var group, level int
		if n, _ := fmt.Sscanf(entry, "%d,%d,%d", &code, &group, &level); n != 3 || group != 0 || level < 0 || level >= bestLevel {
			continue
		}
		// An X keycode is the Linux key code plus 8.
		if code <= 8 || code-8 > maxKey {
			continue
		}
		best, bestLevel = code-8, level
	}
	if best == 0 {
		return nil
	}
	return append(slices.Clone(levels[bestLevel]), best)
}
