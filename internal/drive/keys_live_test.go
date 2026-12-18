//go:build live

package drive_test

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/drive"
	"github.com/hk9890/werft/internal/livetest"
)

// TestKeysLive: chords that Keyboard sends back to back reach the keyboard of
// the guest, every key down and up, none dropped by the queue of QEMU.
// Control: the guest reads no key event before the chords.
func TestKeysLive(t *testing.T) {
	h := livetest.Connect(t)
	g := livetest.NewGuest(t, h, "werft-test-keys-a")
	g.Boot()
	g.Run("udevadm settle; ls /dev/input/by-path/*i8042*-event-kbd")

	g.Run("nohup sh -c 'cat /dev/input/by-path/*i8042*-event-kbd > /tmp/events' </dev/null >/dev/null 2>&1 & sleep 1")
	if keys := keyEvents(t, g); len(keys) != 0 {
		t.Fatalf("control: the guest read key events before any was sent: %v", keys)
	}

	// Named keys only, so Keyboard asks the guest for no layout. The text
	// console reads them as harmless escape sequences.
	round := []string{"shift+f1", "f2", "ctrl+f3", "shift+home", "end", "f5", "ctrl+shift+f6"}
	codes := map[string]uint32{"shift": 42, "ctrl": 29, "f1": 59, "f2": 60, "f3": 61, "f5": 63, "f6": 64, "home": 102, "end": 107}
	var combos []string
	var downs []string
	for range 6 {
		combos = append(combos, round...)
		for _, combo := range round {
			for _, key := range strings.Split(combo, "+") {
				downs = append(downs, fmt.Sprintf("%04x", codes[key]))
			}
		}
	}
	k := drive.Keyboard{H: h, Domain: g.Name, Sleep: time.Sleep}
	livetest.Must(t, k.Press(context.Background(), combos), "press the chords")

	var got []string
	held := map[string]bool{}
	ups := 0
	for _, e := range keyEvents(t, g) {
		code := fmt.Sprintf("%04x", e.code)
		switch e.value {
		case 1:
			if held[code] {
				t.Fatalf("key %s went down twice without an up", code)
			}
			held[code] = true
			got = append(got, code)
		case 0:
			if !held[code] {
				t.Fatalf("key %s went up without a down", code)
			}
			held[code] = false
			ups++
		}
	}
	if !slices.Equal(got, downs) {
		t.Fatalf("keys down in the guest:\n%v\nwant:\n%v", got, downs)
	}
	if ups != len(downs) {
		t.Fatalf("%d keys went up in the guest, want %d", ups, len(downs))
	}
}

type keyEvent struct {
	code  uint16
	value int32
}

// keyEvents are the key events in /tmp/events of g. One event of the kernel
// is 24 bytes: the time, then the type, the code and the value. A key is type
// 1; the value is 1 for down, 0 for up and 2 for a repeat.
func keyEvents(t *testing.T, g *livetest.Guest) []keyEvent {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(g.Run("base64 -w0 /tmp/events")))
	livetest.Must(t, err, "decode the events of the guest")
	var keys []keyEvent
	for e := range slices.Chunk(data, 24) {
		if len(e) == 24 && binary.LittleEndian.Uint16(e[16:]) == 1 {
			keys = append(keys, keyEvent{binary.LittleEndian.Uint16(e[18:]), int32(binary.LittleEndian.Uint32(e[20:]))})
		}
	}
	return keys
}
