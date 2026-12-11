//go:build live

package libvirt_test

import (
	"testing"

	golibvirt "github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket/dialers"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/livetest"
	"github.com/hk9890/werft/internal/virt"
)

// A lease and a release rest on two claims about a pool that a host reboot
// left inactive: libvirt reaches none of its volumes, by name or by path,
// and a start makes them reachable again. EnsurePool sets autostart on the
// pool it defines, so that a reboot does not leave it inactive. The test
// stops the pool itself, as a reboot does, so it makes a pool of its own.
func TestInactivePoolHidesItsVolumes(t *testing.T) {
	h := livetest.Connect(t)
	raw := rawConnect(t)
	const pool = "werft-test-pool-reboot"
	removePool(raw, pool)
	t.Cleanup(func() { removePool(raw, pool) })

	livetest.Must(t, virt.EnsurePool(h, pool, "/var/lib/libvirt/images/"+pool), "ensure pool")
	info, err := h.PoolInfo(pool)
	livetest.Must(t, err, "pool info")
	p, err := raw.StoragePoolLookupByName(pool)
	livetest.Must(t, err, "look up pool")
	autostart, err := raw.StoragePoolGetAutostart(p)
	livetest.Must(t, err, "pool autostart")
	if !info.Active || autostart == 0 {
		t.Fatalf("pool after EnsurePool: active %v, autostart %d; want both", info.Active, autostart)
	}
	vol, err := h.CreateVolume(pool, "<volume><name>"+pool+".img</name><capacity unit='M'>1</capacity></volume>")
	livetest.Must(t, err, "create volume")

	// Control: an active pool gives the volume by its path.
	if _, name, err := h.VolumeByPath(vol.Path); err != nil || name != vol.Name {
		t.Fatalf("VolumeByPath in an active pool = %q, %v", name, err)
	}

	livetest.Must(t, raw.StoragePoolDestroy(p), "stop pool")
	if _, _, err := h.VolumeByPath(vol.Path); !failure.Is(err, failure.NotFound) {
		t.Errorf("VolumeByPath in an inactive pool = %v, want not_found", err)
	}
	if _, err := h.VolumePath(pool, vol.Name); err == nil {
		t.Error("VolumePath in an inactive pool succeeded")
	}

	livetest.Must(t, virt.ActivatePool(h, pool), "activate pool")
	if _, name, err := h.VolumeByPath(vol.Path); err != nil || name != vol.Name {
		t.Errorf("VolumeByPath after ActivatePool = %q, %v", name, err)
	}
}

// rawConnect is a go-libvirt connection for what the port does not offer:
// stop and remove a pool.
func rawConnect(t *testing.T) *golibvirt.Libvirt {
	t.Helper()
	l := golibvirt.NewWithDialer(dialers.NewLocal())
	if err := l.ConnectToURI(golibvirt.QEMUSystem); err != nil {
		t.Skipf("no libvirt: %v", err)
	}
	t.Cleanup(func() { _ = l.Disconnect() })
	return l
}

// removePool deletes the volumes, the directory and the definition of the
// test pool name, and accepts a pool that is gone.
func removePool(l *golibvirt.Libvirt, name string) {
	p, err := l.StoragePoolLookupByName(name)
	if err != nil {
		return
	}
	_ = l.StoragePoolCreate(p, 0)
	if vols, _, err := l.StoragePoolListAllVolumes(p, 1, 0); err == nil {
		for _, v := range vols {
			_ = l.StorageVolDelete(v, 0)
		}
	}
	_ = l.StoragePoolDestroy(p)
	_ = l.StoragePoolDelete(p, 0)
	_ = l.StoragePoolUndefine(p)
}
