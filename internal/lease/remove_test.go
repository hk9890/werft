package lease_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

// TestReleaseKeepsTheDomainWhenTheOverlayStays: the domain is the only way
// to find the overlay again, so a failed overlay delete keeps it, and the
// next release ends the work.
func TestReleaseKeepsTheDomainWhenTheOverlayStays(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	f.FailOn("DeleteVolume", failure.New(failure.Failed, "injected"))
	if _, err := lease.Release(e, l.ID); err == nil {
		t.Fatal("Release with a failing overlay delete succeeded")
	}
	if _, err := f.Domain(l.Domain); err != nil {
		t.Errorf("Release undefined %s although its overlay stays: %v", l.Domain, err)
	}
	f.FailOn("DeleteVolume", nil)
	if name, err := lease.Release(e, l.ID); err != nil || name != l.Domain {
		t.Fatalf("second Release = %q, %v", name, err)
	}
	if volumes, _ := f.Volumes("werft"); slices.Contains(volumes, l.Domain+".qcow2") {
		t.Errorf("the overlay is left: %v", volumes)
	}
	if _, err := f.Domain(l.Domain); !failure.Is(err, failure.NotFound) {
		t.Errorf("%s is left: %v", l.Domain, err)
	}
	if _, err := os.Stat(e.Dir.Lease(l.ID)); !os.IsNotExist(err) {
		t.Errorf("the lease directory is left: %v", err)
	}
}

// TestStartNamesALeftOverlay: a define that fails leaves no domain, so
// werft release cannot find an overlay whose delete failed; the error names
// the command that deletes it.
func TestStartNamesALeftOverlay(t *testing.T) {
	f := world(t)
	f.FailOn("DefineDomain", failure.New(failure.Failed, "injected"))
	f.FailOn("DeleteVolume", failure.New(failure.Failed, "injected"))
	_, err := lease.Start(env(t, f, &shell{up: true}), record(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), "virsh -c qemu:///system vol-delete --pool werft werft-vm-plain-") ||
		strings.Contains(err.Error(), "werft release") {
		t.Errorf("Start = %v, want the vol-delete command of the overlay", err)
	}
}

// noCID is the fake whose running domains have no vsock CID.
type noCID struct{ *virttest.Fake }

func (h noCID) DomainXML(name string, inactive bool) (string, error) {
	text, err := h.Fake.DomainXML(name, inactive)
	return regexp.MustCompile(`(?s)<vsock.*</vsock>`).ReplaceAllString(text, ""), err
}

// TestStartWithoutVsockCID: a guest with systemd 256 or later is reached
// over vsock only, so a running lease without a CID fails and is released.
func TestStartWithoutVsockCID(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.H = noCID{f}
	if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.Failed) || !strings.Contains(err.Error(), "no vsock CID") {
		t.Fatalf("Start = %v, want failed for the missing vsock CID", err)
	}
	if domains, _ := f.Domains(); len(domains) != 0 {
		t.Errorf("domains left: %v", domains)
	}
	if volumes, _ := f.Volumes("werft"); len(volumes) != 2 {
		t.Errorf("volumes left: %v", volumes)
	}
	if entries, _ := os.ReadDir(e.Dir.Leases()); len(entries) != 0 {
		t.Errorf("lease directories left: %v", entries)
	}
}

// TestStartRefusesATakenLeaseDirectory: the directory of another lease with
// the same ID stays, and nothing is created.
func TestStartRefusesATakenLeaseDirectory(t *testing.T) {
	defer lease.SetNewID("abc123")()
	f := world(t)
	e := env(t, f, &shell{up: true})
	must(t, os.MkdirAll(e.Dir.Lease("abc123"), 0o700))
	before := len(f.Calls())
	if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.Conflict) {
		t.Fatalf("Start = %v, want conflict", err)
	}
	for _, c := range f.Calls()[before:] {
		if strings.HasPrefix(c, "CreateVolume") || strings.HasPrefix(c, "DefineDomain") {
			t.Errorf("a refused lease called %s", c)
		}
	}
	if _, err := os.Stat(e.Dir.Lease("abc123")); err != nil {
		t.Errorf("the other lease directory is gone: %v", err)
	}
}

// TestReleaseStopsWhenTheDestroyFails: the VM can still run. Undefine
// would make it transient, which no werft command finds again, and the
// overlay is still in use; a second release ends the work.
func TestReleaseStopsWhenTheDestroyFails(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	f.FailOn("DestroyDomain", failure.New(failure.Timeout, "cannot acquire state change lock"))
	if _, err := lease.Release(e, l.ID); err == nil {
		t.Fatal("Release with a failing destroy succeeded")
	}
	if _, err := f.Domain(l.Domain); err != nil {
		t.Errorf("Release undefined %s: %v", l.Domain, err)
	}
	if volumes, _ := f.Volumes("werft"); !slices.Contains(volumes, l.Domain+".qcow2") {
		t.Errorf("Release deleted the overlay of a VM that can still run: %v", volumes)
	}
	if _, err := os.Stat(e.Dir.Lease(l.ID)); err != nil {
		t.Errorf("Release removed the lease directory: %v", err)
	}
	f.FailOn("DestroyDomain", nil)
	if name, err := lease.Release(e, l.ID); err != nil || name != l.Domain {
		t.Fatalf("second Release = %q, %v", name, err)
	}
}

// otherLease defines and starts werft-vm-plain-abc123, a lease of another
// state directory, with its overlay when overlay is true.
func otherLease(t *testing.T, f *virttest.Fake, overlay bool) {
	t.Helper()
	if overlay {
		_, err := f.CreateVolume("werft", "<volume><name>werft-vm-plain-abc123.qcow2</name><capacity>0</capacity></volume>")
		must(t, err)
	}
	_, err := f.DefineDomain("<domain type='kvm'><name>werft-vm-plain-abc123</name><memory unit='MiB'>1024</memory></domain>")
	must(t, err)
	must(t, f.StartDomain("werft-vm-plain-abc123"))
}

// TestStartBeforeItsDefineNamesNoRelease: before the define, werft release
// of the ID can find another lease's domain, so the error names the lease
// directory that is left.
func TestStartBeforeItsDefineNamesNoRelease(t *testing.T) {
	defer lease.SetNewID("abc123")()
	f := world(t)
	otherLease(t, f, true)
	e := env(t, f, &shell{up: true})
	newKey := e.NewKey
	e.NewKey = func(path string) error {
		if err := newKey(path); err != nil {
			return err
		}
		return os.Chmod(e.Dir.Leases(), 0o500)
	}
	t.Cleanup(func() { _ = os.Chmod(e.Dir.Leases(), 0o700) })
	_, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "remove the lease directory "+e.Dir.Lease("abc123")) ||
		strings.Contains(err.Error(), "werft release") {
		t.Errorf("Start = %v, want the lease directory named, and no werft release", err)
	}
}

// TestStartLeavesAnotherLeaseOfItsName: a lease of another state directory
// can draw the same ID. A failed start removes only what it made.
func TestStartLeavesAnotherLeaseOfItsName(t *testing.T) {
	for _, tc := range []struct {
		name    string
		overlay bool
	}{{"overlay taken", true}, {"domain taken", false}} {
		t.Run(tc.name, func(t *testing.T) {
			defer lease.SetNewID("abc123")()
			f := world(t)
			otherLease(t, f, tc.overlay)
			if _, err := lease.Start(env(t, f, &shell{up: true}), record(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.Conflict) {
				t.Fatalf("Start = %v, want conflict", err)
			}
			if s, err := f.DomainState("werft-vm-plain-abc123"); err != nil || s != virt.StateRunning {
				t.Errorf("the other lease is %v, %v; want running", s, err)
			}
			volumes, _ := f.Volumes("werft")
			if slices.Contains(volumes, "werft-vm-plain-abc123.qcow2") != tc.overlay {
				t.Errorf("volumes = %v, want the other lease's overlay only when it had one", volumes)
			}
		})
	}
}
