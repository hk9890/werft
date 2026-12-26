//go:build live

package console_test

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/livetest"
	"github.com/hk9890/werft/internal/virt"
)

// TestDarkAndWakeLive proves the QEMU behavior that Dark and Wake rest on, on
// a guest with a virtio display, as the stock images have: a display that
// the guest blanks after an idle time becomes the QEMU placeholder, Dark
// counts it as dark, and the wake key brings the picture back.
func TestDarkAndWakeLive(t *testing.T) {
	h := livetest.Connect(t)
	g := livetest.NewGuest(t, h, "werft-test-cn-dark")
	g.Boot()

	// Control: the text console of the booted guest is a picture.
	waitFor(t, h, g.Name, false, 0, 30*time.Second)

	// The Linux console blanks after one minute without input, and a key
	// press unblanks it, as a login screen does after its idle delay.
	g.Run(`printf '\033[9;1]' >/dev/tty1`)
	img, err := console.Decode(waitFor(t, h, g.Name, true, 65*time.Second, 2*time.Minute))
	livetest.Must(t, err, "decode the screen of the blanked display")
	if !lit(img) {
		t.Fatal("the blanked display is all black, not the QEMU placeholder")
	}

	// Control: without a key press the display stays blank, so the picture
	// after the wake key comes from the key.
	time.Sleep(5 * time.Second)
	if dark, err := console.Dark(screenshot(t, h, g.Name)); err != nil || !dark {
		t.Fatalf("the blanked display came back by itself: Dark = %v, %v", dark, err)
	}

	livetest.Must(t, console.Wake(h, g.Name), "press the wake key")
	waitFor(t, h, g.Name, false, 2*time.Second, 10*time.Second)
}

// lit reports whether a pixel of img is not black.
func lit(img image.Image) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r, g, bl, _ := img.At(x, y).RGBA(); r|g|bl != 0 {
				return true
			}
		}
	}
	return false
}

func screenshot(t *testing.T, h virt.Hypervisor, domain string) []byte {
	t.Helper()
	var buf bytes.Buffer
	_, err := h.Screenshot(domain, &buf)
	livetest.Must(t, err, "screenshot of "+domain)
	return buf.Bytes()
}

// waitFor waits first, then takes a screenshot of domain every 5 s until
// Dark gives want, for up to timeout, and returns the last one. It takes few
// screenshots: a go-libvirt screenshot can deadlock the connection, about
// once in some hundred (werft-9p4eiy).
func waitFor(t *testing.T, h virt.Hypervisor, domain string, want bool, first, timeout time.Duration) []byte {
	t.Helper()
	time.Sleep(first)
	deadline := time.Now().Add(timeout)
	for {
		shot := screenshot(t, h, domain)
		if dark, err := console.Dark(shot); err == nil && dark == want {
			return shot
		}
		if time.Now().After(deadline) {
			t.Fatalf("the screen of %s did not get Dark = %v within %v", domain, want, first+timeout)
		}
		time.Sleep(5 * time.Second)
	}
}
