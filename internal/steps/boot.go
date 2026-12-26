// Package steps holds the built-in steps of prepare and provision
// (docs/user-guide/recipes.md), and the fixed step list of prepare.
package steps

import (
	"bytes"
	"fmt"
	"io"
	"time"

	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guestboot"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/virt"
)

// Timeouts. The person timeouts wait for someone at the guest's window.
const (
	sshTimeout       = 300 * time.Second
	sessionTimeout   = 180 * time.Second
	mountTimeout     = 60 * time.Second
	shutdownTimeout  = 120 * time.Second
	addressTimeout   = 60 * time.Second
	sshdBootTimeout  = 60 * time.Second
	personTimeout    = 3600 * time.Second
	stickBackTimeout = 15 * time.Second
	pollInterval     = 3 * time.Second
)

func hasLUKSMarker(r *pipeline.Run, domain string) bool {
	desc, err := r.H.DomainDescription(domain)
	return err == nil && domxml.HasLUKSMarker(desc)
}

// declareDiskPassword declares the guest password, which must be typeable,
// when the build VM's disk asks for it at boot.
func declareDiskPassword(r *pipeline.Run) {
	if hasLUKSMarker(r, r.BuildVM) {
		r.Declare(pipeline.GuestPassword, r.PasswordSpec, console.Typeable)
	}
}

func declarePassword(r *pipeline.Run) {
	r.Declare(pipeline.GuestPassword, r.PasswordSpec)
}

// Reset forces off the build VM and reverts it to a reset point.
type Reset struct{ Label string }

func (s Reset) label() string {
	if s.Label == "" {
		return resetpoint.ProvisionBase
	}
	return s.Label
}

func (s Reset) Check(r *pipeline.Run) error {
	if err := resetpoint.Guard(r.H, r.Domain); err != nil {
		return err
	}
	ok, err := resetpoint.Has(r.H, r.Domain, s.label())
	if err != nil {
		return err
	}
	if !ok {
		return failure.New(failure.NotFound, "%s has no reset point '%s'; take it with: werft prepare %s", r.Domain, s.label(), r.Domain)
	}
	if state, err := r.H.DomainState(r.Domain); err != nil || state == virt.StateShutOff {
		return err
	}
	r.Ask(r.Domain + " is running and will be reset to '" + s.label() + "'. Everything in it is lost.")
	return nil
}

func (s Reset) Run(r *pipeline.Run) error {
	off, err := shutOff(r)
	if err != nil {
		return err
	}
	if !off {
		r.Printf("Forcing %s off", r.Domain)
		if err := r.H.DestroyDomain(r.Domain); err != nil {
			return err
		}
	}
	r.Printf("Resetting %s to '%s'", r.Domain, s.label())
	return resetpoint.Revert(r.H, r.Domain, s.label())
}

func shutOff(r *pipeline.Run) (bool, error) {
	s, err := r.H.DomainState(r.Domain)
	if err != nil {
		return false, failure.Wrap(failure.KindOf(err), err, "could not read the state of %s", r.Domain)
	}
	return s == virt.StateShutOff, nil
}

// Boot starts the domain. An encrypted guest takes no address before its
// disk is open, so the password is typed first, once: keys sent before the
// prompt are lost, and cryptsetup allows few tries. While it waits for the
// prompt it probes SSH: a person can open the disk in a viewer, and a
// desktop that moves never holds still. A domain that runs already gets no
// keys: its screen can be a desktop, and the password would go to the
// window that has focus.
type Boot struct{}

func (Boot) Check(r *pipeline.Run) error {
	declareDiskPassword(r)
	return nil
}

func (Boot) Run(r *pipeline.Run) error { return boot(r) }

func boot(r *pipeline.Run) error {
	r.TypedHint = ""
	running, err := r.Running()
	if err != nil {
		return err
	}
	if running {
		if hasLUKSMarker(r, r.Domain) {
			r.Printf("%s runs already, so werft types no disk password; if its console asks for it, type it there: %s", r.Domain, ViewerCommand(r.Domain))
		}
		return nil
	}
	// Only the probe of an encrypted guest needs the leases. Without them it
	// counts more refusals as an open disk, and werft then types nothing.
	before, _ := virt.DomainLeases(r.H, r.Domain)
	if err := r.H.StartDomain(r.Domain); err != nil {
		return err
	}
	r.Printf("%s started (headless, no window)", r.Domain)
	if !hasLUKSMarker(r, r.Domain) {
		return nil
	}
	_, err = r.OpenDisk(guestboot.Disk{
		Password:      r.Secret(pipeline.GuestPassword),
		TypedHint:     fmt.Sprintf("look at its console (%s): an empty disk password prompt means the password went to a screen before the prompt; a prompt again after a 'wrong' or 'No key available' line means the disk refused it; nothing types it twice", ViewerCommand(r.Domain)),
		Opened:        r.DiskOpened(r.User, before),
		EarlierViewer: r.Host.EarlierViewer,
	})
	if failure.Is(err, failure.Timeout) {
		if _, serr := r.Running(); serr != nil {
			return failure.Wrap(failure.KindOf(serr), serr, "waiting for the disk prompt")
		}
		return failure.Wrap(failure.Timeout, err, "look at its console: %s; if the console shows a desktop, the disk was opened by hand; close the old viewer windows and run again", ViewerCommand(r.Domain))
	}
	return err
}

// WaitSSH waits until sshd in the guest answers and sets the address.
type WaitSSH struct{}

func (WaitSSH) Check(*pipeline.Run) error { return nil }

func (WaitSSH) Run(r *pipeline.Run) error { return waitSSH(r) }

func waitSSH(r *pipeline.Run) error {
	if err := r.WaitLogin(sshTimeout, "no SSH answer from "+r.Domain, func() (bool, string) { return r.TryReach("true") }); err != nil {
		return err
	}
	r.Printf("SSH answers in %s at %s", r.Domain, r.Addr.Host)
	return nil
}

// Poweroff powers the guest off from inside. ACPI goes through the desktop
// session, which may answer with a dialog nobody sees, and Omarchy ignores
// it. Inhibitors are skipped for the same reason.
type Poweroff struct{}

func (Poweroff) Check(r *pipeline.Run) error {
	declarePassword(r)
	return nil
}

func (Poweroff) Run(r *pipeline.Run) error { return poweroff(r) }

func poweroff(r *pipeline.Run) error {
	r.Printf("Powering %s off from inside", r.Domain)
	_ = r.Shell.Run(r.Ctx, r.Addr, rootPoweroff, guest.Line(r.Secret(pipeline.GuestPassword)), io.Discard, io.Discard)
	var stateErr error
	err := r.Poll(shutdownTimeout, pollInterval, r.Domain+" did not power off", func() bool {
		var off bool
		off, stateErr = shutOff(r)
		return off || stateErr != nil
	})
	if stateErr != nil {
		return stateErr
	}
	if err != nil {
		return err
	}
	r.Printf("%s is shut off", r.Domain)
	return nil
}

var rootPoweroff = guest.RootCommand("systemctl poweroff --check-inhibitors=no")

// Reboot powers the guest off from inside, boots it and waits for SSH.
type Reboot struct{}

func (Reboot) Check(r *pipeline.Run) error {
	declarePassword(r)
	declareDiskPassword(r)
	return nil
}

func (Reboot) Run(r *pipeline.Run) error {
	if err := poweroff(r); err != nil {
		return err
	}
	if err := boot(r); err != nil {
		return err
	}
	return waitSSH(r)
}

// sshReply tries one login at addr through shell. answered is set when sshd
// answered, accepted when it let the login in.
func sshReply(r *pipeline.Run, shell guest.Shell, addr string) (accepted, answered bool) {
	var stderr bytes.Buffer
	a := r.Addr
	a.Host = addr
	err := shell.Run(r.Ctx, a, "true", nil, io.Discard, &stderr)
	if err == nil {
		return true, true
	}
	return false, guestboot.Answered(false, stderr.String())
}
