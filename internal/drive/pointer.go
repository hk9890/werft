package drive

import (
	"fmt"
	"time"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/virt"
)

// Buttons are the pointer buttons of Click; a wheel button turns the wheel by
// one notch per click.
var Buttons = []virt.Button{virt.ButtonLeft, virt.ButtonMiddle, virt.ButtonRight, virt.ButtonWheelUp, virt.ButtonWheelDown}

const (
	// movePause lets the guest move the pointer before the button goes down.
	movePause = 100 * time.Millisecond
	// buttonPause is the time between press and release. Two clicks with it
	// are a double click.
	buttonPause = 50 * time.Millisecond
)

// Click moves the pointer to the pixel x, y of the screen of domain and
// clicks button count times. warn gets a note when the click can land
// elsewhere.
func Click(h virt.Hypervisor, domain string, x, y int, button virt.Button, count int, sleep func(time.Duration), warn func(string)) error {
	text, err := h.DomainXML(domain, false)
	if err != nil {
		return err
	}
	d, err := domxml.Parse(text)
	if err != nil {
		return failure.Wrap(failure.Failed, err, "the definition of %s", domain)
	}
	if !domxml.HasTablet(d) {
		return failure.New(failure.Unsupported, "%s has no tablet input device, so a click cannot name a place on its screen; %s", domain, resealHint("add one to the build VM"))
	}
	if !domxml.VMPortOff(d) {
		warn(fmt.Sprintf("%s does not turn vmport off, so its VMware mouse can take the pointer and the click can land elsewhere; take a screenshot to see where it landed, and %s", domain, resealHint("set <vmport state='off'/> in the build VM")))
	}
	width, height, err := screenSize(h, domain)
	if err != nil {
		return err
	}
	if x < 0 || y < 0 || x >= width || y >= height {
		return failure.New(failure.Usage, "%d %d is outside the screen of %dx%d", x, y, width, height)
	}
	if err := h.MovePointer(domain, onAxis(x, width), onAxis(y, height)); err != nil {
		return err
	}
	sleep(movePause)
	for range count {
		for _, down := range []bool{true, false} {
			if err := h.PressButton(domain, button, down); err != nil {
				return err
			}
			sleep(buttonPause)
		}
	}
	sleep(Settle)
	return nil
}

// resealHint is how a change of the VM hardware reaches a lease. A provision
// starts from the definition that provision-base holds.
func resealHint(change string) string {
	return change + ", retake its provision-base, and seal it again; the full tier needs a new werft provision before its seal"
}

// onAxis is the middle of pixel p of size pixels on the axis of the tablet.
func onAxis(p, size int) uint32 {
	return uint32((2*p + 1) * (virt.PointerMax + 1) / (2 * size))
}
