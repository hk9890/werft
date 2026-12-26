package virt

import (
	"path/filepath"
	"strings"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
)

// LocateDisk is disk of domain with its pool and volume. It refuses a network
// disk, which no storage call of werft reaches.
func LocateDisk(h Hypervisor, domain string, disk domxml.Disk) (domxml.Disk, error) {
	if !disk.Local() {
		return domxml.Disk{}, failure.New(failure.Unsupported, "disk %s of %s is a network disk; werft copies only a disk in a storage pool of this host", disk.Target, domain)
	}
	if disk.Pool != "" {
		return disk, nil
	}
	pool, vol, err := h.VolumeByPath(disk.Source)
	if err != nil {
		return domxml.Disk{}, failure.Wrap(failure.KindOf(err), err, "disk %s is in no storage pool", disk.Source)
	}
	disk.Pool, disk.Volume = pool, vol
	return disk, nil
}

// LastWrites is the time of the last write to each writable disk of the
// shut-off domain, as one text. Two equal texts mean that the domain did not
// run in between: a boot writes to the disk. The domain state alone does not
// show a run that ended.
func LastWrites(h Hypervisor, domain string) (string, error) {
	text, err := h.DomainXML(domain, true)
	if err != nil {
		return "", err
	}
	d, err := domxml.Parse(text)
	if err != nil {
		return "", err
	}
	var times []string
	for _, disk := range domxml.WritableDisks(d) {
		located, err := LocateDisk(h, domain, disk)
		if err != nil {
			return "", err
		}
		info, err := h.VolumeInfo(located.Pool, located.Volume)
		if err != nil {
			return "", err
		}
		times = append(times, located.Pool+"/"+located.Volume+" "+info.Written)
	}
	return strings.Join(times, "\n"), nil
}

// EnsurePool makes the directory pool name at path exist, built and active.
// A pool it defines gets autostart, so libvirt starts it at each host boot:
// a pool that libvirt does not start holds its volumes out of reach after a
// reboot. It leaves the autostart of a pool that exists as it is: that pool
// can be the user's, and libvirt refuses autostart on a transient pool.
// Runs that call it at the same time all succeed: a conflict means another
// run did the step first. On an active pool it only reads.
func EnsurePool(h Hypervisor, name, path string) error {
	info, err := h.PoolInfo(name)
	if failure.Is(err, failure.NotFound) {
		if err := doneByAnyone(h.DefinePool(name, path)); err != nil {
			return err
		}
		if err := doneByAnyone(h.BuildPool(name)); err != nil {
			return err
		}
		if err := h.SetPoolAutostart(name); err != nil {
			return err
		}
		info, err = h.PoolInfo(name)
	}
	if err != nil {
		return err
	}
	return activate(h, name, info)
}

// ActivatePool starts the pool name when it is inactive, as it is after a
// host reboot when libvirt does not start it. libvirt reaches the volumes
// of an active pool only. It fails with failure.NotFound when there is no
// such pool.
func ActivatePool(h Hypervisor, name string) error {
	info, err := h.PoolInfo(name)
	if err != nil {
		return err
	}
	return activate(h, name, info)
}

func activate(h Hypervisor, name string, info PoolInfo) error {
	if info.Active {
		return nil
	}
	if err := doneByAnyone(h.StartPool(name)); err != nil {
		return err
	}
	info, err := h.PoolInfo(name)
	if err == nil && !info.Active {
		err = failure.New(failure.Failed, "pool %s is not active after start", name)
	}
	return err
}

// PoolAt is the pool that covers the directory dir, empty when none does.
// libvirt allows one pool per directory.
func PoolAt(h Hypervisor, dir string) (string, error) {
	pools, err := h.Pools()
	if err != nil {
		return "", err
	}
	for _, p := range pools {
		if filepath.Clean(p.Path) == filepath.Clean(dir) {
			return p.Name, nil
		}
	}
	return "", nil
}

func doneByAnyone(err error) error {
	if failure.Is(err, failure.Conflict) {
		return nil
	}
	return err
}

// NVRAMDir is where libvirt keeps the NVRAM files of its domains.
const NVRAMDir = "/var/lib/libvirt/qemu/nvram"

// NVRAMPool is the pool werft makes for NVRAMDir when no pool covers it.
const NVRAMPool = "nvram"

// FindNVRAM is the pool and name of the NVRAM volume at path, and changes
// nothing. For a file in NVRAMDir that no pool lists, pool is empty:
// NVRAMVolume makes a pool list it.
func FindNVRAM(h Hypervisor, path string) (pool, name string, err error) {
	pool, name, err = h.VolumeByPath(path)
	if failure.Is(err, failure.NotFound) && filepath.Dir(path) == NVRAMDir {
		return "", filepath.Base(path), nil
	}
	return pool, name, err
}

// NVRAMVolume is the pool and name of the NVRAM volume at path. libvirt
// keeps the NVRAM files of NVRAMDir in no pool by itself, and a pool lists a
// new file only after a refresh. So for a file there that no pool lists,
// NVRAMVolume refreshes the pool on NVRAMDir, or makes NVRAMPool when no
// pool covers it, and looks again. It starts an inactive pool on NVRAMDir.
// It fails with failure.NotFound only when no pool lists the file.
func NVRAMVolume(h Hypervisor, path string) (pool, name string, err error) {
	pool, name, err = h.VolumeByPath(path)
	if !failure.Is(err, failure.NotFound) || filepath.Dir(path) != NVRAMDir {
		return pool, name, err
	}
	pool, err = nvramPool(h)
	if err != nil {
		return "", "", poolError(err, "list the storage pools")
	}
	if err := EnsurePool(h, pool, NVRAMDir); err != nil {
		return "", "", poolError(err, "make the storage pool "+pool+" for "+NVRAMDir)
	}
	if err := h.RefreshPool(pool); err != nil {
		return "", "", poolError(err, "refresh the storage pool "+pool)
	}
	return h.VolumeByPath(path)
}

// poolError keeps the kind of a pool error, but never NotFound: that kind
// of NVRAMVolume says that no pool lists the file.
func poolError(err error, what string) error {
	kind := failure.KindOf(err)
	if kind == failure.NotFound {
		kind = failure.Failed
	}
	return failure.Wrap(kind, err, "%s", what)
}

// nvramPool is the pool that covers NVRAMDir, or NVRAMPool when none does.
func nvramPool(h Hypervisor) (string, error) {
	pool, err := PoolAt(h, NVRAMDir)
	if pool == "" && err == nil {
		pool = NVRAMPool
	}
	return pool, err
}
