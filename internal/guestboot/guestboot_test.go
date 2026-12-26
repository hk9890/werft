package guestboot_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/console"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guestboot"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

// session is a session on the domain vm, whose waits take no time.
func session(h virt.Hypervisor) *guestboot.Session {
	return (&guestboot.Session{H: h, Out: &bytes.Buffer{}, Domain: "vm", Sleep: func(time.Duration) {}}).Init()
}

// running is a fake with the running domain vm: one NIC, and devices.
func running(t *testing.T, devices string) *virttest.Fake {
	t.Helper()
	f := virttest.New()
	if _, err := f.DefineDomain("<domain type='kvm'><name>vm</name><devices><interface type='network'><mac address='52:54:00:00:00:01'/><source network='default'/></interface>" + devices + "</devices></domain>"); err != nil {
		t.Fatal(err)
	}
	if err := f.StartDomain("vm"); err != nil {
		t.Fatal(err)
	}
	return f
}

const hint = "check the disk password of vm"

func opened(t *testing.T, f *virttest.Fake) *guestboot.Session {
	t.Helper()
	s := session(&virttest.PromptScreen{Fake: f})
	byHand, err := s.OpenDisk(guestboot.Disk{Password: "pw", TypedHint: hint})
	if err != nil || byHand {
		t.Fatalf("OpenDisk = %v, %v", byHand, err)
	}
	return s
}

func TestOpenDiskTypesOnce(t *testing.T) {
	f := running(t, "")
	s := opened(t, f)
	// p, w, Enter.
	if keys := f.SentKeys("vm"); len(keys) != 3 {
		t.Errorf("keys = %v, want the password and Enter once", keys)
	}
	if out := s.Out.(*bytes.Buffer).String(); strings.Contains(out, "pw") {
		t.Errorf("the password shows in the output:\n%s", out)
	}
}

// TestOpenDiskAsksOnceMoreBeforeItTypes: the disk opens between the last
// screenshot and the first key.
func TestOpenDiskAsksOnceMoreBeforeItTypes(t *testing.T) {
	f := running(t, "")
	screen := &virttest.PromptScreen{Fake: f}
	s := session(screen)
	last := console.DefaultPrompt.Still + 1
	byHand, err := s.OpenDisk(guestboot.Disk{Password: "pw", TypedHint: hint, Opened: func() bool { return screen.Shots >= last }})
	if err != nil || !byHand || len(f.SentKeys("vm")) != 0 {
		t.Errorf("OpenDisk = %v, %v with the keys %v, want opened by hand and no keys", byHand, err, f.SentKeys("vm"))
	}
	if err := s.WaitLogin(time.Second, "no SSH", refuse("")); err == nil || strings.Contains(err.Error(), hint) {
		t.Errorf("WaitLogin = %v, want no word of a password nobody typed", err)
	}
}

// TestOpenDiskTypesNothingAfterAnInterrupt: Ctrl-C kills the ssh of the last
// probe, which then says nothing about the disk.
func TestOpenDiskTypesNothingAfterAnInterrupt(t *testing.T) {
	f := running(t, "")
	screen := &virttest.PromptScreen{Fake: f}
	s := session(screen)
	ctx, cancel := context.WithCancel(context.Background())
	s.Ctx = ctx
	_, err := s.OpenDisk(guestboot.Disk{Password: "pw", TypedHint: hint, Opened: func() bool {
		if screen.Shots > console.DefaultPrompt.Still {
			cancel()
		}
		return false
	}})
	if !errors.Is(err, context.Canceled) || len(f.SentKeys("vm")) != 0 {
		t.Errorf("OpenDisk = %v with the keys %v, want interrupted and no keys", err, f.SentKeys("vm"))
	}
}

func TestDiskOpenedAsksOnlyTheGuest(t *testing.T) {
	old := virt.DHCPLease{MAC: "52:54:00:00:00:01", IP: "192.0.2.1", Expiry: 10}
	f := running(t, "")
	f.AddDHCPLease("default", old)
	s := session(f)
	s.Shell = sshd{errors.New("Permission denied (publickey).")}
	if s.DiskOpened("tester", []virt.DHCPLease{old})() {
		t.Error("the machine at the address of the last boot counts as the guest")
	}
	s.Shell = sshd{}
	if !s.DiskOpened("tester", []virt.DHCPLease{old})() {
		t.Error("a login at the lease of a resumed guest is no answer")
	}
	s.Shell = sshd{errors.New("Permission denied (publickey).")}
	renewed := old
	renewed.Expiry = 20
	f.AddDHCPLease("default", renewed)
	if !s.DiskOpened("tester", []virt.DHCPLease{old})() {
		t.Error("sshd at the renewed lease is no answer")
	}
	f = running(t, "<vsock model='virtio'><cid auto='yes'/></vsock>")
	f.FailOn("DHCPLeases", failure.New(failure.Failed, "lost the network"))
	s = session(f)
	s.Shell = sshd{errors.New("Permission denied (publickey).")}
	if !s.DiskOpened("tester", nil)() {
		t.Error("sshd over vsock is no answer when the leases cannot be read")
	}
}

func refuse(said string) func() (bool, string) { return func() (bool, string) { return false, said } }

func TestWaitLoginExplainsATimeout(t *testing.T) {
	const denied = "Permission denied (publickey)."
	for _, tt := range []struct {
		name, said    string
		typed, blames bool
	}{
		{"no answer", "", false, false},
		{"no answer after the password", "", true, true},
		{"another ssh error after the password", "Connection timed out", true, true},
		{"a refused key after the password", denied, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := running(t, "")
			s := session(f)
			if tt.typed {
				s = opened(t, f)
			}
			err := s.WaitLogin(time.Minute, "no SSH", refuse(tt.said))
			if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "no SSH within 1m0s") {
				t.Fatalf("WaitLogin = %v, want a timeout", err)
			}
			if strings.Contains(err.Error(), hint) != tt.blames {
				t.Errorf("WaitLogin = %v, want the hint on the password: %v", err, tt.blames)
			}
			if said := "the last ssh try said: " + tt.said; strings.HasSuffix(err.Error(), said) != (tt.said != "") {
				t.Errorf("WaitLogin = %v, want what ssh said at the end", err)
			}
		})
	}
}

// TestTheHintStaysAfterALogin: a guest that reboots by itself waits at its disk
// prompt again, and nothing types there.
func TestTheHintStaysAfterALogin(t *testing.T) {
	s := opened(t, running(t, ""))
	if err := s.WaitLogin(time.Minute, "no SSH", func() (bool, string) { return true, "" }); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitLogin(time.Minute, "no SSH", refuse("")); err == nil || !strings.Contains(err.Error(), hint) {
		t.Errorf("WaitLogin = %v, want the hint", err)
	}
}

func TestWaitAddress(t *testing.T) {
	old := virt.DHCPLease{MAC: "52:54:00:00:00:01", IP: "192.168.122.5", Expiry: 10}
	renewed := old
	renewed.Expiry = 20

	f := running(t, "<vsock model='virtio'><cid auto='yes'/></vsock>")
	if got, err := session(f).WaitAddress(time.Minute, guest.VsockSystemd, nil); err != nil || got != "vsock/3" {
		t.Errorf("over vsock = %q, %v", got, err)
	}
	f.FailOn("DomainXML", failure.New(failure.Failed, "lost the connection to libvirt"))
	if _, err := session(f).WaitAddress(time.Minute, guest.VsockSystemd, nil); err == nil || !strings.Contains(err.Error(), "lost the connection") {
		t.Errorf("without libvirt = %v, want its error", err)
	}

	f = running(t, "")
	f.AddDHCPLease("default", old)
	if _, err := session(f).WaitAddress(time.Minute, guest.TCPSystemd, []virt.DHCPLease{old}); !failure.Is(err, failure.Timeout) {
		t.Errorf("with the lease of the last boot alone = %v, want a timeout", err)
	}
	if _, err := opened(t, f).WaitAddress(time.Minute, guest.TCPSystemd, []virt.DHCPLease{old}); err == nil || !strings.Contains(err.Error(), hint) {
		t.Errorf("after the password = %v, want the hint: a locked guest takes no address", err)
	}
	f.AddDHCPLease("default", renewed)
	if got, err := session(f).WaitAddress(time.Minute, guest.TCPSystemd, []virt.DHCPLease{old}); err != nil || got != old.IP {
		t.Errorf("with a renewed lease = %q, %v", got, err)
	}
}

func TestAddressDoesNotWait(t *testing.T) {
	f := running(t, "")
	if got, err := session(f).Address(guest.TCPSystemd, nil); err != nil || got != "" {
		t.Errorf("without a lease = %q, %v, want none", got, err)
	}
	f.AddDHCPLease("default", virt.DHCPLease{MAC: "52:54:00:00:00:01", IP: "192.168.122.5"})
	if got, err := session(f).Address(guest.TCPSystemd, nil); err != nil || got != "192.168.122.5" {
		t.Errorf("with a lease = %q, %v", got, err)
	}
}

func TestAnswered(t *testing.T) {
	for said, want := range map[string]bool{
		"": false, "Connection refused": false,
		"Can't open user config file /state/ssh_config: Permission denied": false,
		"tester@vsock/3: Permission denied (publickey).":                   true,
	} {
		if got := guestboot.Answered(false, said); got != want {
			t.Errorf("Answered of a try that said %q = %v, want %v", said, got, want)
		}
	}
	if !guestboot.Answered(true, "") {
		t.Error("a login is no answer")
	}
}

// lateLease is a guest whose sshd is not on vsock, and that takes its lease
// while the vsock login fails.
type lateLease struct{ f *virttest.Fake }

func (s lateLease) Run(_ context.Context, addr guest.Addr, _ string, _ io.Reader, _, _ io.Writer) error {
	if strings.HasPrefix(addr.Host, "vsock/") {
		s.f.AddDHCPLease("default", virt.DHCPLease{MAC: "52:54:00:00:00:01", IP: "192.0.2.1", Expiry: 10})
		return errors.New("no sshd")
	}
	return nil
}

func TestDiskOpenedSeesALeaseTakenDuringTheVsockLogin(t *testing.T) {
	f := running(t, "<vsock model='virtio'><cid auto='yes'/></vsock>")
	s := session(f)
	s.Shell = lateLease{f}
	if !s.DiskOpened("tester", nil)() {
		t.Error("the probe missed the new lease")
	}
}

type sshd struct{ err error }

func (s sshd) Run(_ context.Context, _ guest.Addr, _ string, _ io.Reader, _, stderr io.Writer) error {
	if s.err != nil {
		_, _ = io.WriteString(stderr, s.err.Error()+"\n\n")
	}
	return s.err
}

func TestLogin(t *testing.T) {
	s := session(virttest.New())
	s.Shell = sshd{}
	if ok, said := s.Login(guest.Addr{User: "tester", Host: "vsock/3"}); !ok || said != "" {
		t.Errorf("Login = %v, %q", ok, said)
	}
	s.Shell = sshd{errors.New("Connection refused")}
	if ok, said := s.Login(guest.Addr{User: "tester", Host: "vsock/3"}); ok || said != "Connection refused" {
		t.Errorf("refused Login = %v, %q", ok, said)
	}
}

func TestPollLoginPausesGrow(t *testing.T) {
	r := session(virttest.New())
	r.Now = func() time.Time { return time.Time{} }
	var pauses []time.Duration
	r.Sleep = func(d time.Duration) { pauses = append(pauses, d) }
	err := r.PollLogin(20*time.Second, "no SSH", func() bool { return false })
	if !failure.Is(err, failure.Timeout) || err.Error() != "no SSH within 20s" {
		t.Fatalf("err = %v", err)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 5 * time.Second}
	if !slices.Equal(pauses, want) {
		t.Errorf("pauses = %v, want %v", pauses, want)
	}
}

// TestPollCountsTheTimeOfATry: an ssh try takes seconds, and a wait that
// counted only its pauses would run far past its timeout.
func TestPollCountsTheTimeOfATry(t *testing.T) {
	r := session(virttest.New())
	var now time.Time
	r.Now = func() time.Time { return now }
	r.Sleep = func(d time.Duration) { now = now.Add(d) }
	tries := 0
	err := r.Poll(20*time.Second, time.Second, "no SSH", func() bool {
		tries++
		now = now.Add(9 * time.Second)
		return false
	})
	if !failure.Is(err, failure.Timeout) || tries != 3 {
		t.Errorf("Poll of 20s with tries of 9s = %v after %d tries, want a timeout after 3", err, tries)
	}
	now = time.Time{}
	if err := r.Poll(time.Second, time.Second, "no SSH", func() bool { now = now.Add(time.Minute); return true }); err != nil {
		t.Errorf("Poll whose last try succeeds after the timeout = %v", err)
	}
}
