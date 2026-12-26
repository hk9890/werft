//go:build live

package libvirt_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/livetest"
	"github.com/hk9890/werft/internal/virt"
)

// TestPointerLive: MovePointer and PressButton reach the input devices of the
// guest. Control: the guest reads no pointer event before the calls.
func TestPointerLive(t *testing.T) {
	h := livetest.Connect(t)
	g := livetest.NewGuest(t, h, "werft-test-ptr-a")
	g.Boot()
	g.Run("modprobe usbhid; udevadm settle; ls /dev/input/by-id/*Tablet*event-mouse")

	// One event of the kernel is 24 bytes: the time, then the type, the code
	// and the value. The tablet reports x as code 0 and y as code 1 of type 3,
	// and the left button as code 110 hex of type 1.
	g.Run("nohup sh -c 'cat /dev/input/by-id/*Tablet*event-mouse > /tmp/events' </dev/null >/dev/null 2>&1 & sleep 1")
	const events = "od -An -v -w24 -tx2 /tmp/events | awk '{print $9, $10, $11}'"
	if out := g.Run(events); strings.TrimSpace(out) != "" {
		t.Fatalf("control: the guest read events before any was sent:\n%s", out)
	}
	// QEMU gives the pointer to the tablet once the guest polls it, some time
	// after the read began, and drops what comes before.
	livetest.Eventually(t, 20*time.Second, "pointer events in the guest", func() bool {
		livetest.Must(t, h.MovePointer(g.Name, 0x1234, virt.PointerMax), "move the pointer")
		livetest.Must(t, h.PressButton(g.Name, virt.ButtonLeft, true), "press the button")
		livetest.Must(t, h.PressButton(g.Name, virt.ButtonLeft, false), "release the button")
		out := g.Run(events)
		for _, want := range []string{"0003 0000 1234", "0003 0001 7fff", "0001 0110 0001", "0001 0110 0000"} {
			if !strings.Contains(out, want) {
				return false
			}
		}
		return true
	})
}
