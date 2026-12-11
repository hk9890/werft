package lease_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/virttest"
)

// rebootedWorld is world after a host reboot, with a pool that an older
// werft made: libvirt does not start it at boot.
func rebootedWorld(t *testing.T) *virttest.Fake {
	t.Helper()
	f := virttest.New()
	must(t, f.DefinePool("werft", "/werft"))
	must(t, f.StartPool("werft"))
	_, err := f.CreateVolume("werft", "<volume><name>vm-plain-20261102.qcow2</name><capacity unit='G'>20</capacity></volume>")
	must(t, err)
	_, err = f.CreateVolume("werft", "<volume><name>vm-plain-20261102_VARS.qcow2</name><capacity>0</capacity></volume>")
	must(t, err)
	f.RebootHost()
	return f
}

func TestStartAfterHostRebootStartsThePool(t *testing.T) {
	f := rebootedWorld(t)
	if info, _ := f.PoolInfo("werft"); info.Active {
		t.Fatal("control: the pool is active after the reboot")
	}
	if _, err := lease.Start(env(t, f, &shell{up: true}), record(), lease.Options{Owner: "agent"}); err != nil {
		t.Fatalf("Start after a host reboot = %v", err)
	}
}

// TestStartMakesNothingWhenThePoolDoesNotStart: the lease stops before its
// key, overlay and domain.
func TestStartMakesNothingWhenThePoolDoesNotStart(t *testing.T) {
	f := rebootedWorld(t)
	f.FailOn("StartPool", failure.New(failure.Failed, "injected"))
	e := env(t, f, &shell{up: true})
	before := len(f.Calls())
	if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.Failed) {
		t.Fatalf("Start = %v, want the failed pool start", err)
	}
	for _, c := range f.Calls()[before:] {
		if strings.HasPrefix(c, "CreateVolume") || strings.HasPrefix(c, "DefineDomain") {
			t.Errorf("a lease on a pool that does not start called %s", c)
		}
	}
	if _, err := os.Stat(e.Dir.Leases()); !os.IsNotExist(err) {
		t.Errorf("the leases directory exists: %v", err)
	}
}

// TestReleaseAfterHostRebootDeletesTheOverlay: libvirt finds a volume by
// its path only in an active pool, and the domain is the only record of
// the overlay.
func TestReleaseAfterHostRebootDeletesTheOverlay(t *testing.T) {
	f := rebootedWorld(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	f.RebootHost()
	if _, _, err := f.VolumeByPath("/werft/" + l.Domain + ".qcow2"); !failure.Is(err, failure.NotFound) {
		t.Fatalf("control: the overlay is found in an inactive pool: %v", err)
	}
	if name, err := lease.Release(f, e.Dir, "werft-", l.ID); err != nil || name != l.Domain {
		t.Fatalf("Release = %q, %v", name, err)
	}
	if volumes, _ := f.Volumes("werft"); slices.Contains(volumes, l.Domain+".qcow2") {
		t.Errorf("the overlay is left: %v", volumes)
	}
}

// TestReleaseKeepsTheLeaseWhenThePoolDoesNotStart: without the pool, the
// overlay cannot be found, and the domain is the only record of it.
func TestReleaseKeepsTheLeaseWhenThePoolDoesNotStart(t *testing.T) {
	f := rebootedWorld(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	f.RebootHost()
	f.FailOn("StartPool", failure.New(failure.Failed, "injected"))
	if _, err := lease.Release(f, e.Dir, "werft-", l.ID); err == nil || !strings.Contains(err.Error(), "virsh -c qemu:///system pool-start werft") {
		t.Fatalf("Release with a pool that does not start = %v, want the command that starts it", err)
	}
	if _, err := f.Domain(l.Domain); err != nil {
		t.Errorf("Release undefined %s: %v", l.Domain, err)
	}
}
