package lease_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

func TestRunning(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	var out bytes.Buffer
	e.Out = &out
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent", Lifetime: time.Hour})
	must(t, err)
	out.Reset()
	got, err := lease.Running(e, l.ID)
	if err != nil || got.Domain != l.Domain || got.User != "tester" || out.Len() != 0 {
		t.Errorf("Running = %+v, %v, output %q", got, err, out.String())
	}

	at := func(d time.Duration) lease.Env {
		e := e
		e.Now = func() time.Time { return l.Created.Add(d) }
		return e
	}
	if _, err := lease.Running(at(51*time.Minute), l.ID); err != nil || !strings.Contains(out.String(), "expires in 9m0s") || !strings.Contains(out.String(), "werft extend "+l.ID) {
		t.Errorf("Running 9 minutes before the expiry = %v, output %q, want a warning", err, out.String())
	}
	if _, err := lease.Running(at(time.Hour), l.ID); !failure.Is(err, failure.NotFound) || !strings.Contains(err.Error(), "expired") {
		t.Errorf("Running of an expired lease = %v, want not_found", err)
	}
	if _, err := f.Domain(l.Domain); err != nil {
		t.Errorf("Running released the expired lease: %v", err)
	}
	other := e
	other.Dir = state.Dir(t.TempDir())
	if _, err := lease.Running(other, l.ID); !failure.Is(err, failure.NotFound) {
		t.Errorf("Running of a lease of another state directory = %v, want not_found", err)
	}
	for id, kind := range map[string]failure.Kind{"zzzzzz": failure.NotFound, "../x": failure.Usage, l.Domain: failure.Usage} {
		if _, err := lease.Running(e, id); !failure.Is(err, kind) {
			t.Errorf("Running(%q) = %v, want %s", id, err, kind)
		}
	}
	f.SetState(l.Domain, virt.StateShutOff)
	if _, err := lease.Running(e, l.ID); !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "shut off") {
		t.Errorf("Running of a shut-off lease = %v, want conflict", err)
	}
	f.SetState(l.Domain, virt.StateRunning)
	must(t, os.Remove(l.SSHConfig))
	if _, err := lease.Running(e, l.ID); !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "still boots") {
		t.Errorf("Running of a lease that boots = %v, want conflict", err)
	}
}

// runShell answers every command with err, and keeps the command.
type runShell struct {
	err error
	cmd string
}

func (s *runShell) Run(_ context.Context, _ guest.Addr, cmd string, _ io.Reader, stdout, _ io.Writer) error {
	s.cmd = cmd
	_, _ = io.WriteString(stdout, "out")
	return s.err
}

// TestRun: the status of the command decides the error kind, and a dropped
// connection has no status.
func TestRun(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	for name, tt := range map[string]struct {
		err  error
		exit *int
		kind failure.Kind
	}{
		"success":         {nil, new(int), ""},
		"failure":         {&guest.ExitError{Code: 3}, func() *int { n := 3; return &n }(), failure.CommandFailed},
		"lost connection": {errors.New("connection reset"), nil, failure.Failed},
	} {
		sh := &runShell{err: tt.err}
		e.Shell = func(string) guest.Shell { return sh }
		var out bytes.Buffer
		exit, err := lease.Run(e, l, "make test", nil, &out, io.Discard)
		if (exit == nil) != (tt.exit == nil) || exit != nil && *exit != *tt.exit || (tt.kind == "") != (err == nil) || tt.kind != "" && !failure.Is(err, tt.kind) {
			t.Errorf("%s: Run = %v, %v, want %v, %s", name, exit, err, tt.exit, tt.kind)
		}
		if out.String() != "out" || !strings.Contains(sh.cmd, "make test") || !strings.Contains(sh.cmd, "show-environment") {
			t.Errorf("%s: command %q gave %q, want the command in the session with its output", name, sh.cmd, out.String())
		}
	}
}

// rebootShell is the guest of a lease. A power-off command drops the
// connection and leaves its domain in state after. An inhibitor blocks a
// shutdown for the next blocked questions, or for good when it is negative;
// as before systemd 257, the power-off itself does not obey it.
type rebootShell struct {
	// locks holds the guest at its disk prompt until keys come after a start.
	locks   bool
	f       *virttest.Fake
	domain  string
	after   virt.State
	blocked int
	refuse  string
	session bool
	// noDisplay is how many times the session has not named its display yet.
	noDisplay int
	// inhibitors replaces the answer to the inhibitor question; listFails
	// makes the question fail.
	inhibitors string
	listFails  bool
	dead       bool
	cmds       []string
}

const (
	inhibitorsFree = `{"type":"a(ssssuu)","data":[[["sleep","UPower","Pause shutdown polling","delay",0,1],["handle-lid-switch","hans","x","block",1000,2],["shutdown:sleep","Unattended Upgrades","x","block-weak",0,3]]]}`
	inhibitorsHeld = `{"type":"a(ssssuu)","data":[[["sleep:shutdown","APT","Installing","block",0,4]]]}`
)

func (s *rebootShell) Run(_ context.Context, _ guest.Addr, cmd string, _ io.Reader, stdout, stderr io.Writer) error {
	s.cmds = append(s.cmds, cmd)
	switch {
	case strings.HasPrefix(cmd, "sudo -n systemctl poweroff"):
		if s.refuse != "" {
			_, _ = io.WriteString(stderr, s.refuse)
			return &guest.ExitError{Code: 1}
		}
		s.f.SetState(s.domain, s.after)
		return errors.New("connection closed")
	case strings.Contains(cmd, "ListInhibitors") && s.listFails:
		_, _ = io.WriteString(stderr, "Failed to connect to bus")
		return &guest.ExitError{Code: 1}
	case strings.Contains(cmd, "ListInhibitors") && s.inhibitors != "":
		_, _ = io.WriteString(stdout, s.inhibitors)
	case strings.Contains(cmd, "ListInhibitors"):
		if s.blocked != 0 {
			s.blocked--
			_, _ = io.WriteString(stdout, inhibitorsHeld)
			return nil
		}
		_, _ = io.WriteString(stdout, inhibitorsFree)
	case strings.Contains(cmd, "WAYLAND_DISPLAY") && s.noDisplay > 0:
		s.noDisplay--
		return &guest.ExitError{Code: guest.NoSession}
	case strings.HasPrefix(cmd, "pgrep") && !s.session:
		return &guest.ExitError{Code: 1}
	case s.dead, cmd == "true" && s.locks && lastCall(s.f, "StartDomain ") > lastCall(s.f, "SendKey "):
		return errors.New("connection refused")
	}
	return nil
}

// lastCall is the index of the last call of f that starts with prefix.
func lastCall(f *virttest.Fake, prefix string) int {
	last := -1
	for i, c := range f.Calls() {
		if strings.HasPrefix(c, prefix) {
			last = i
		}
	}
	return last
}

// rebootable is a running lease of rec whose guest is sh.
func rebootable(t *testing.T, sh *rebootShell, extra string) (lease.Env, lease.Lease, *bytes.Buffer) {
	t.Helper()
	f := world(t)
	e := env(t, f, &shell{up: true})
	if !strings.Contains(extra, "systemd =") {
		extra += "systemd = 259\n"
	}
	must(t, os.WriteFile(e.Dir.Images(), []byte(catalogTOML+"user = \"tester\"\nfamily = \"ubuntu\"\n"+extra), 0o600))
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	sh.f, sh.domain = f, l.Domain
	if sh.after == virt.StateOther {
		sh.after = virt.StateShutOff
	}
	var out bytes.Buffer
	e.Out, e.H = &out, &virttest.PromptScreen{Fake: f}
	e.Shell = func(string) guest.Shell { return sh }
	return e, l, &out
}

// calls are the names of the libvirt calls of f since before that change the
// domain or type at it.
func calls(f *virttest.Fake, before int) []string {
	var got []string
	for _, c := range f.Calls()[before:] {
		if name, _, _ := strings.Cut(c, " "); slices.Contains([]string{"StartDomain", "DestroyDomain", "UndefineDomain", "SendKey"}, name) {
			got = append(got, name)
		}
	}
	return slices.Compact(got)
}

func TestReboot(t *testing.T) {
	sh := &rebootShell{}
	e, l, _ := rebootable(t, sh, "")
	before := len(sh.f.Calls())
	got, err := lease.Reboot(e, l.ID, false)
	must(t, err)
	if got.ID != l.ID || got.SSH != l.SSH || got.State != "running" || !strings.HasPrefix(got.Address, "vsock/") {
		t.Errorf("lease after the reboot = %+v, want %+v", got, l)
	}
	if c := calls(sh.f, before); !slices.Equal(c, []string{"StartDomain"}) {
		t.Errorf("libvirt calls = %v, want one start", c)
	}
	if slices.ContainsFunc(sh.cmds, func(c string) bool { return strings.Contains(c, "WAYLAND_DISPLAY") }) {
		t.Errorf("a lease without a desktop waited for one: %q", sh.cmds)
	}
}

// TestRebootWaitsForTheDesktop: a lease made with Desktop gets its session
// back before the reboot returns.
func TestRebootWaitsForTheDesktop(t *testing.T) {
	sh := &rebootShell{session: true, noDisplay: 3}
	e, l, out := rebootable(t, sh, "")
	// The file that a Desktop lease leaves in its directory.
	must(t, os.WriteFile(filepath.Join(e.Dir.Lease(l.ID), "desktop"), nil, 0o600))
	_, err := lease.Reboot(e, l.ID, false)
	must(t, err)
	if !strings.Contains(out.String(), "Desktop session is up") || sh.noDisplay != 0 {
		t.Errorf("output = %q with %d waits for the display left, want both waits", out.String(), sh.noDisplay)
	}
	off := slices.IndexFunc(sh.cmds, func(c string) bool { return strings.Contains(c, "poweroff") })
	if !slices.ContainsFunc(sh.cmds[off:], func(c string) bool { return strings.Contains(c, "idle-delay 0") }) {
		t.Errorf("commands = %q, want keep_awake again after the boot", sh.cmds)
	}
}

// TestRebootOverDHCPTakesTheNewLease: libvirt keeps the DHCP lease of the
// last boot, so a guest without vsock is reached at the lease it takes after
// the start.
func TestRebootOverDHCPTakesTheNewLease(t *testing.T) {
	sh := &rebootShell{}
	e, l, _ := rebootable(t, sh, "systemd = 255\n")
	text, err := sh.f.DomainXML(l.Domain, true)
	must(t, err)
	d, err := domxml.Parse(text)
	must(t, err)
	mac := domxml.Interfaces(d)[0].MAC
	sh.f.AddDHCPLease("default", virt.DHCPLease{MAC: mac, IP: "192.168.122.40", Expiry: 100})
	e.Sleep = func(time.Duration) {
		if slices.ContainsFunc(sh.f.Calls(), func(c string) bool { return strings.HasPrefix(c, "StartDomain") }) {
			sh.f.AddDHCPLease("default", virt.DHCPLease{MAC: mac, IP: "192.168.122.41", Expiry: 200})
		}
	}
	got, err := lease.Reboot(e, l.ID, false)
	must(t, err)
	config, _ := os.ReadFile(l.SSHConfig)
	if got.Address != "192.168.122.41" || !strings.Contains(string(config), "HostName 192.168.122.41") {
		t.Errorf("address = %s with ssh_config:\n%s\nwant the new lease", got.Address, config)
	}
}

// TestRebootRefusesAPausedLease: a paused VM does not go off by itself, so
// reboot and the commands that use the VM name the release instead.
func TestRebootRefusesAPausedLease(t *testing.T) {
	sh := &rebootShell{}
	e, l, _ := rebootable(t, sh, "")
	sh.f.SetState(l.Domain, virt.StatePaused)
	if _, err := lease.Running(e, l.ID); !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "werft release "+l.ID) || strings.Contains(err.Error(), "reboot") {
		t.Errorf("Running of a paused lease = %v, want conflict that names the release", err)
	}
	before, ran := len(sh.f.Calls()), len(sh.cmds)
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "werft release "+l.ID) {
		t.Errorf("Reboot of a paused lease = %v, want conflict that names the release", err)
	}
	if c := calls(sh.f, before); len(c) != 0 || len(sh.cmds) != ran {
		t.Errorf("a refused reboot made the calls %v and ran %q", c, sh.cmds[ran:])
	}
}

// TestRebootWaitsUntilTheDomainIsOff: libvirt refuses to start a domain that
// still shuts down.
func TestRebootWaitsUntilTheDomainIsOff(t *testing.T) {
	sh := &rebootShell{after: virt.StateShuttingDown}
	e, l, _ := rebootable(t, sh, "")
	polls := 0
	e.Sleep = func(time.Duration) {
		if polls++; polls == 5 {
			sh.f.SetState(l.Domain, virt.StateShutOff)
		}
	}
	if _, err := lease.Reboot(e, l.ID, false); err != nil || polls < 5 {
		t.Errorf("Reboot = %v after %d polls, want success after the domain is off", err, polls)
	}
}

// TestRebootRepairsALeaseThatIsOff: a guest that does not power off in time
// keeps its lease; once it is off, a second reboot only starts it.
func TestRebootRepairsALeaseThatIsOff(t *testing.T) {
	sh := &rebootShell{after: virt.StateRunning}
	e, l, _ := rebootable(t, sh, "")
	before := len(sh.f.Calls())
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "did not shut down") || !strings.Contains(err.Error(), "werft reboot "+l.ID) {
		t.Errorf("Reboot of a guest that stays on = %v, want timeout that names the next step", err)
	}
	if c := calls(sh.f, before); len(c) != 0 {
		t.Errorf("a guest that stays on got the calls %v", c)
	}
	sh.f.SetState(l.Domain, virt.StateShutOff)
	ran := len(sh.cmds)
	got, err := lease.Reboot(e, l.ID, false)
	must(t, err)
	if got.State != "running" || slices.ContainsFunc(sh.cmds[ran:], func(c string) bool { return strings.Contains(c, "poweroff") }) {
		t.Errorf("lease = %+v after %q, want a start alone", got, sh.cmds[ran:])
	}
}

// TestRebootTypesTheDiskPassword: a LUKS lease gets its disk password at the
// new boot, after the start and not before it.
func TestRebootTypesTheDiskPassword(t *testing.T) {
	sh := &rebootShell{locks: true}
	e, l, out := rebootable(t, sh, "luks = true\ndisk_password_pass = \"werft/guest-password\"\n")
	e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pw"}, virttest.NoTerminal{}
	e.EarlierViewer = func(domain string) bool { return domain == l.Domain }
	before := len(sh.f.Calls())
	_, err := lease.Reboot(e, l.ID, false)
	must(t, err)
	if c := calls(sh.f, before); !slices.Equal(c, []string{"StartDomain", "SendKey"}) {
		t.Errorf("libvirt calls = %v, want the start, then the password", c)
	}
	if strings.Contains(out.String(), "pw") {
		t.Errorf("the output shows the disk password: %q", out.String())
	}
	if !strings.Contains(out.String(), "warning: a viewer from an earlier run is open on "+l.Domain) {
		t.Errorf("no word on the open viewer: %q", out.String())
	}

	sh.locks = false
	before = len(sh.f.Calls())
	if _, err := lease.Reboot(e, l.ID, false); err != nil {
		t.Fatal(err)
	}
	if c := calls(sh.f, before); !slices.Equal(c, []string{"StartDomain"}) {
		t.Errorf("libvirt calls = %v for a disk that a person opened, want the start alone", c)
	}

	e.Secrets = virttest.Secrets{}
	ran := len(sh.cmds)
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.SecretUnavailable) || len(sh.cmds) != ran {
		t.Errorf("Reboot without the disk password = %v after %q, want secret_unavailable before any command", err, sh.cmds[ran:])
	}
}

func TestRebootWaitsForAnInhibitor(t *testing.T) {
	sh := &rebootShell{blocked: 3}
	e, l, out := rebootable(t, sh, "")
	_, err := lease.Reboot(e, l.ID, false)
	must(t, err)
	if n := strings.Count(out.String(), "blocks the shutdown"); n != 1 || !strings.Contains(out.String(), "APT (Installing)") || sh.blocked != 0 {
		t.Errorf("output = %q with %d blocks left, want one note that names APT", out.String(), sh.blocked)
	}

	sh = &rebootShell{blocked: -1}
	e, l, _ = rebootable(t, sh, "")
	before := len(sh.f.Calls())
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "APT") {
		t.Errorf("Reboot with a lasting inhibitor = %v, want timeout that names it and --force", err)
	}
	if c := calls(sh.f, before); len(c) != 0 {
		t.Errorf("a blocked reboot made the calls %v", c)
	}
	if _, err := lease.Reboot(e, l.ID, true); err != nil {
		t.Errorf("Reboot with force = %v", err)
	}
}

// TestRebootFails: the lease stays after a refused shutdown and after a boot
// that does not come back, which also gets a note about its screen.
func TestRebootFails(t *testing.T) {
	sh := &rebootShell{refuse: "sudo: a password is required\n"}
	e, l, _ := rebootable(t, sh, "")
	before := len(sh.f.Calls())
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), "a password is required") {
		t.Errorf("a refused shutdown = %v", err)
	}
	if c := calls(sh.f, before); len(c) != 0 {
		t.Errorf("a refused shutdown made the calls %v", c)
	}

	sh = &rebootShell{dead: true}
	e, l, _ = rebootable(t, sh, "")
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "its last screen is in") || !strings.Contains(err.Error(), "werft release "+l.ID) {
		t.Errorf("a boot without SSH = %v, want timeout with the screen and the release", err)
	}
	if _, err := sh.f.Domain(l.Domain); err != nil {
		t.Errorf("the lease is gone after a failed reboot: %v", err)
	}

	sh = &rebootShell{}
	e, l, _ = rebootable(t, sh, "")
	sh.f.FailOn("StartDomain", failure.New(failure.Failed, "no memory"))
	if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), "did not start") || !strings.Contains(err.Error(), "werft reboot "+l.ID+" again") {
		t.Errorf("a start that fails = %v, want failed that names the next reboot", err)
	}
	if _, err := sh.f.Domain(l.Domain); err != nil {
		t.Errorf("the lease is gone after a failed start: %v", err)
	}

	for name, sh := range map[string]*rebootShell{"no answer": {listFails: true}, "an odd answer": {inhibitors: `{"type":"a(ssssuu)","data":[[["shutdown","x"]]]}`}} {
		e, l, _ := rebootable(t, sh, "")
		before, ran := len(sh.f.Calls()), len(sh.cmds)
		if _, err := lease.Reboot(e, l.ID, false); !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), "what blocks its shutdown; nothing changed") {
			t.Errorf("%s about inhibitors = %v, want failed that says nothing changed", name, err)
		}
		if c := calls(sh.f, before); len(c) != 0 || slices.ContainsFunc(sh.cmds[ran:], func(c string) bool { return strings.Contains(c, "poweroff") }) {
			t.Errorf("%s about inhibitors made the calls %v and ran %q", name, c, sh.cmds[ran:])
		}
	}
}
