// Package guestboot brings a started guest up to its first SSH login: it types
// the disk password at the console, finds the address, waits for the login, and
// says why a wait failed. provision, lease, seal and werft start use it. The
// caller starts the domain, because each one does other work around the start.
package guestboot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/virt"
)

// Session is one domain and what a wait for its guest needs.
type Session struct {
	Ctx   context.Context
	H     virt.Hypervisor
	Shell guest.Shell
	// Out gets progress, never a password.
	Out   io.Writer
	Sleep func(time.Duration)
	// Now is the clock that times each try of Poll; nil means time.Now.
	Now    func() time.Time
	Domain string

	// TypedHint is Disk.TypedHint once OpenDisk typed the password. It stays
	// after a login, because a guest that reboots locks its disk again. Clear it
	// when a new start brings no typed password.
	TypedHint string
}

// Init fills in what the caller left out.
func (s *Session) Init() *Session {
	if s.Ctx == nil {
		s.Ctx = context.Background()
	}
	if s.Sleep == nil {
		s.Sleep = s.pause
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	return s
}

func (s *Session) Printf(format string, args ...any) {
	_, _ = fmt.Fprintf(s.Out, format+"\n", args...)
}

// pause sleeps for d, and ends early when the run is interrupted.
func (s *Session) pause(d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-s.Ctx.Done():
	case <-t.C:
	}
}

// Poll calls cond every interval until it is true. It fails with
// failure.Timeout, "<what> within <timeout>", once the calls and the pauses
// between them took timeout, and when the run is interrupted. A call that
// runs when timeout passes still ends.
func (s *Session) Poll(timeout, interval time.Duration, what string, cond func() bool) error {
	return s.poll(timeout, func(int) time.Duration { return interval }, what, cond)
}

// PollLogin is Poll for SSH logins: the pauses between the attempts grow
// as guest.LoginPause says.
func (s *Session) PollLogin(timeout time.Duration, what string, cond func() bool) error {
	return s.poll(timeout, guest.LoginPause, what, cond)
}

func (s *Session) poll(timeout time.Duration, pause func(attempt int) time.Duration, what string, cond func() bool) error {
	waited := time.Duration(0)
	for attempt := 1; ; attempt++ {
		if err := s.Ctx.Err(); err != nil {
			return failure.Wrap(failure.Failed, err, "interrupted while waiting: %s", what)
		}
		started := s.Now()
		if cond() {
			return nil
		}
		waited += s.Now().Sub(started)
		if waited >= timeout {
			return failure.New(failure.Timeout, "%s within %v", what, timeout)
		}
		d := min(pause(attempt), timeout-waited)
		s.Sleep(d)
		waited += d
	}
}

// Disk is how OpenDisk opens the encrypted disk of a guest.
type Disk struct {
	Password string
	// TypedHint is what a later timeout of WaitAddress or WaitLogin says about
	// the typed password: the guest gives no sign that the disk refused it.
	TypedHint string
	// Opened, when set, reports whether the disk is open already, as Answered
	// tells: a person can have opened it in a viewer window. Its desktop never
	// holds still, and its login screen holds still as a prompt does.
	Opened func() bool
	// EarlierViewer, when set, reports a viewer window that an earlier run left
	// open on the domain: a person can type in it.
	EarlierViewer func(domain string) bool
}

// RefusedPassword is the TypedHint of seal and lease. It names no console: they
// remove a domain that failed its first boot, and only a lease that fails to
// reboot stays. of is what has the password.
func RefusedPassword(of string) string {
	return "the disk can have refused the typed password, and nothing types it twice; check the disk password of " + of
}

// OpenDisk waits for the disk password prompt at the console of the started
// domain and types the password once: keys sent before the prompt are lost, and
// cryptsetup allows few tries. byHand is set when the disk was open already and
// OpenDisk typed nothing. The error names no viewer: a caller whose domain stays
// after a failure adds it.
func (s *Session) OpenDisk(d Disk) (byHand bool, err error) {
	s.TypedHint = ""
	if d.EarlierViewer != nil && d.EarlierViewer(s.Domain) {
		s.Printf("warning: a viewer from an earlier run is open on %s; type nothing in it while werft waits for the disk prompt", s.Domain)
	}
	s.Printf("Waiting for the disk password prompt of %s", s.Domain)
	p := console.DefaultPrompt
	p.Sleep, p.Opened = s.Sleep, d.Opened
	err = console.WaitForPrompt(s.Ctx, s.H, s.Domain, p)
	// The wait asks Opened only now and then: ask once more before typing.
	if errors.Is(err, console.ErrOpened) || (err == nil && d.Opened != nil && d.Opened()) {
		s.Printf("The disk of %s was opened already, by hand; werft typed nothing", s.Domain)
		return true, nil
	}
	if err == nil && s.Ctx.Err() != nil {
		err = failure.Wrap(failure.Failed, s.Ctx.Err(), "interrupted before werft typed the disk password of %s", s.Domain)
	}
	if err != nil {
		return false, err
	}
	s.Printf("Typing the disk password of %s at its console", s.Domain)
	s.TypedHint = d.TypedHint
	return false, console.Type(s.H, s.Domain, d.Password)
}

// WaitAddress is vsock/<cid> when the guest has SSH over AF_VSOCK, as systemd
// tells, else the IPv4 DHCP lease of its MAC that the guest took or renewed
// after before was read: libvirt keeps the leases of an earlier boot, and a new
// domain has none. Known limit: the caller keeps trying the address found first
// for a guest that takes a second one during boot.
func (s *Session) WaitAddress(timeout time.Duration, systemd int, before []virt.DHCPLease) (string, error) {
	if systemd >= guest.VsockSystemd {
		return s.Address(systemd, before)
	}
	s.Printf("Waiting up to %v for a DHCP lease of %s", timeout, s.Domain)
	var ip string
	err := s.Poll(timeout, 2*time.Second, "no DHCP lease for "+s.Domain, func() bool {
		ip, _ = s.Address(systemd, before)
		return ip != ""
	})
	return ip, s.explain(err, "")
}

// Address is WaitAddress without the wait: empty when the guest has no new DHCP
// lease yet.
func (s *Session) Address(systemd int, before []virt.DHCPLease) (string, error) {
	if systemd >= guest.VsockSystemd {
		return virt.VsockAddress(s.H, s.Domain)
	}
	now, err := virt.DomainLeases(s.H, s.Domain)
	if err != nil {
		return "", err
	}
	return virt.CurrentIP(virt.NewLeases(before, now)), nil
}

// WaitLogin calls try until it logs in. A timeout ends with what the last ssh
// try said: "Permission denied (publickey)." means that the guest answered and
// refused the key, so its disk is open.
func (s *Session) WaitLogin(timeout time.Duration, what string, try func() (ok bool, said string)) error {
	var said string
	err := s.PollLogin(timeout, what, func() bool {
		var ok bool
		ok, said = try()
		return ok
	})
	return s.explain(err, said)
}

// explain adds to a timeout what ssh said last, and the hint about a typed disk
// password unless sshd answered.
func (s *Session) explain(err error, said string) error {
	if !failure.Is(err, failure.Timeout) {
		return err
	}
	if said != "" {
		err = failure.New(failure.Timeout, "%v; the last ssh try said: %s", err, said)
	}
	if s.TypedHint != "" && !Answered(false, said) {
		err = failure.Wrap(failure.Timeout, err, "%s", s.TypedHint)
	}
	return err
}

// Answered says whether an SSH try shows that sshd of the guest runs, so its
// disk is open: the try logged in, or sshd refused the key and named the methods
// it takes. Known limit: an sshd
// in the initramfs, which a guest can have to unlock its disk, looks the same.
func Answered(ok bool, said string) bool {
	return ok || strings.Contains(said, "Permission denied (")
}

// DiskOpened makes the Opened probe of a build VM: whether sshd of the domain
// answers a login of user, over vsock or at a DHCP lease. before are the leases
// from before the start. Another machine can have the address of one of them by
// now, so a refusal there says nothing, and only a login counts: a domain that
// resumes from a managed save does not renew its lease at once.
func (s *Session) DiskOpened(user string, before []virt.DHCPLease) func() bool {
	return func() bool {
		cid, _ := virt.DomainAddresses(s.H, s.Domain)
		if cid != "" && Answered(s.Login(guest.Addr{User: user, Host: cid})) {
			return true
		}
		// Read after the vsock login, which takes seconds: the guest can take its
		// lease meanwhile. An error leaves the networks that did answer.
		now, _ := virt.DomainLeases(s.H, s.Domain)
		renewed := virt.NewLeases(before, now)
		return slices.ContainsFunc(now, func(l virt.DHCPLease) bool {
			ok, said := s.Login(guest.Addr{User: user, Host: l.IP})
			return ok || slices.Contains(renewed, l) && Answered(ok, said)
		})
	}
}

// Login tries one SSH login at addr. said is why it failed, as guest.LastLine
// reads it.
func (s *Session) Login(addr guest.Addr) (ok bool, said string) {
	var stderr bytes.Buffer
	if s.Shell.Run(s.Ctx, addr, "true", nil, io.Discard, &stderr) == nil {
		return true, ""
	}
	return false, guest.LastLine(stderr.String())
}
