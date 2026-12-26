package steps

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"libvirt.org/go/libvirtxml"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guest/assets"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/virt"
)

// Clone replaces the build VM's clone, <build VM>-full, with a new copy of
// the shut-off build VM, and makes the clone the domain of the steps after
// it. The copy gets its own disk volumes in the pools of the originals, and
// the build VM's virt-manager viewer settings: virt-manager keeps them per
// domain UUID, and the clone's UUID is new.
type Clone struct {
	// Bases are the labels of the reset steps that can be the last one before
	// the clone: a reset with a family can be skipped. An empty label stands for
	// no reset. A reset replaces the definition of the build VM, so Check reads
	// the one of each reset point.
	Bases []string
}

func target(r *pipeline.Run) string { return r.BuildVM + resetpoint.FullSuffix }

func (c Clone) Check(r *pipeline.Run) error {
	var srcs []cloneSource
	for _, base := range c.Bases {
		d, err := definition(r, base)
		if err != nil {
			return err
		}
		src, err := sources(r.H, d)
		if err != nil {
			return err
		}
		srcs = append(srcs, src)
	}
	t := target(r)
	exists, err := requireShutOff(r.H, t)
	if err != nil {
		return err
	}
	if !exists {
		return checkLeftovers(r.H, srcs, t)
	}
	r.Ask(t + " exists and will be replaced. Everything in it is lost.")
	return nil
}

// checkLeftovers refuses a volume that the clone name needs, when no domain
// name exists: a removal that failed half-way leaves one, and the copy would
// fail on it after the whole recipe ran.
func checkLeftovers(h virt.Hypervisor, srcs []cloneSource, name string) error {
	var left []poolVolume
	for _, src := range srcs {
		var needed []poolVolume
		for i, disk := range src.disks {
			needed = append(needed, poolVolume{disk.Pool, diskCopy(name, i, disk.Format)})
		}
		if src.nvram != nil && src.nvram.pool != "" {
			needed = append(needed, poolVolume{src.nvram.pool, nvramCopy(name, src.nvramFormat)})
		}
		for _, v := range needed {
			_, err := h.VolumeInfo(v.pool, v.name)
			if err != nil && !failure.Is(err, failure.NotFound) {
				return err
			}
			if err == nil && !slices.Contains(left, v) {
				left = append(left, v)
			}
		}
	}
	if len(left) > 0 {
		return failure.New(failure.Conflict, "there is no VM %s, but volumes with its name are left; %s", name, deleteHint(left))
	}
	return nil
}

// deleteHint is how the user deletes volumes that no VM has any more.
func deleteHint(volumes []poolVolume) string {
	var cmds []string
	for _, v := range volumes {
		cmds = append(cmds, fmt.Sprintf("virsh -c qemu:///system vol-delete --pool %s %s", v.pool, v.name))
	}
	return "delete them when you do not need them: " + strings.Join(cmds, "; ")
}

// definition is the definition of the build VM at the reset point base, or the
// current one when base is empty.
func definition(r *pipeline.Run, base string) (*libvirtxml.Domain, error) {
	if base != "" {
		return resetpoint.Definition(r.H, r.BuildVM, base)
	}
	return inactive(r.H, r.BuildVM)
}

func inactive(h virt.Hypervisor, name string) (*libvirtxml.Domain, error) {
	text, err := h.DomainXML(name, true)
	if err != nil {
		return nil, err
	}
	return domxml.Parse(text)
}

// requireShutOff fails with failure.Conflict unless the domain name is shut
// off or does not exist, and reports whether it exists.
func requireShutOff(h virt.Hypervisor, name string) (bool, error) {
	state, err := h.DomainState(name)
	if failure.Is(err, failure.NotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if state != virt.StateShutOff {
		return true, failure.New(failure.Conflict, "%s is %s; provision replaces it, so it must be shut off first", name, state)
	}
	return true, nil
}

// Run refuses a running source: a copy of the disk and NVRAM of a running
// guest is inconsistent. It checks the clone again: the run took long since
// preflight, and virt-manager can have started it in between.
func (Clone) Run(r *pipeline.Run) error {
	state, err := r.H.DomainState(r.Domain)
	if err != nil {
		return err
	}
	if state != virt.StateShutOff {
		return failure.New(failure.Conflict, "%s is %s; clone copies its disk, so a poweroff step must come before clone", r.Domain, state)
	}
	t := target(r)
	exists, err := requireShutOff(r.H, t)
	if err != nil {
		return err
	}
	d, err := inactive(r.H, r.Domain)
	if err != nil {
		return err
	}
	src, err := sources(r.H, d)
	if err != nil {
		return err
	}
	if err := src.listNVRAM(r.H); err != nil {
		return err
	}
	if exists {
		r.Printf("Removing the old %s", t)
		if err := RemoveClone(r.H, t); err != nil {
			return err
		}
	}
	if r.CloneWrites, err = virt.LastWrites(r.H, r.Domain); err != nil {
		return err
	}
	r.Printf("Cloning %s to %s", r.Domain, t)
	from, err := r.H.Domain(r.Domain)
	if err != nil {
		return err
	}
	paths, created, err := copyDisks(r.H, src.disks, t)
	nvram := ""
	if err == nil {
		nvram, created, err = copyNVRAM(r.H, src, t, created)
	}
	if err == nil {
		err = defineClone(r.H, src.domain, t, paths, nvram)
	}
	if err != nil {
		for _, v := range created {
			_ = r.H.DeleteVolume(v.pool, v.name)
		}
		return failure.Wrap(failure.KindOf(err), err, "%s itself is intact", r.Domain)
	}
	to, err := r.H.Domain(t)
	if err != nil {
		return err
	}
	if err := r.Host.CopyViewerSettings(from.UUID, to.UUID); err != nil {
		r.Printf("Could not copy virt-manager's viewer settings to %s; its window opens with the defaults", t)
	}
	r.Domain, r.Addr = t, guest.Addr{}
	return nil
}

type poolVolume struct{ pool, name string }

// cloneSource is a domain with the storage volumes of its writable disks and
// of its NVRAM, when it has one.
type cloneSource struct {
	domain      *libvirtxml.Domain
	disks       []domxml.Disk
	nvram       *poolVolume
	nvramPath   string
	nvramFormat string
}

// sources finds the volume of each writable disk of d and of its NVRAM, and
// changes nothing. A network disk, and a disk or NVRAM outside every storage
// pool, fail. An NVRAM in virt.NVRAMDir that no pool lists yet has no pool:
// listNVRAM makes one list it.
func sources(h virt.Hypervisor, d *libvirtxml.Domain) (cloneSource, error) {
	src := cloneSource{domain: d}
	for _, disk := range domxml.WritableDisks(d) {
		located, err := virt.LocateDisk(h, d.Name, disk)
		if err != nil {
			return cloneSource{}, err
		}
		src.disks = append(src.disks, located)
	}
	if nv, ok := domxml.NVRAMOf(d); ok && nv.Path != "" {
		pool, vol, err := virt.FindNVRAM(h, nv.Path)
		if err != nil {
			return cloneSource{}, failure.Wrap(failure.KindOf(err), err, "NVRAM %s of %s is in no storage pool", nv.Path, d.Name)
		}
		src.nvram, src.nvramPath, src.nvramFormat = &poolVolume{pool, vol}, nv.Path, nv.Format
	}
	return src, nil
}

// listNVRAM makes a storage pool list the NVRAM when none does yet.
func (src *cloneSource) listNVRAM(h virt.Hypervisor) error {
	if src.nvram == nil || src.nvram.pool != "" {
		return nil
	}
	pool, vol, err := virt.NVRAMVolume(h, src.nvramPath)
	if err != nil {
		return failure.Wrap(failure.KindOf(err), err, "NVRAM %s of %s is in no storage pool", src.nvramPath, src.domain.Name)
	}
	src.nvram = &poolVolume{pool, vol}
	return nil
}

func defineClone(h virt.Hypervisor, d *libvirtxml.Domain, name string, paths map[string]string, nvram string) error {
	c, err := domxml.Clone(d, name, paths, nvram)
	if err != nil {
		return err
	}
	text, err := c.Marshal()
	if err != nil {
		return err
	}
	_, err = h.DefineDomain(text)
	return err
}

// diskCopy is the volume name of the copy of disk i for the domain name.
func diskCopy(name string, i int, format string) string {
	if i > 0 {
		name = fmt.Sprintf("%s-%d", name, i)
	}
	if format == "qcow2" {
		return name + ".qcow2"
	}
	return name + ".img"
}

// nvramCopy is the volume name of the NVRAM copy for the domain name.
func nvramCopy(name, format string) string {
	if format == "qcow2" {
		return name + "_VARS.qcow2"
	}
	return name + "_VARS.fd"
}

// copyDisks copies each disk to a new volume next to it and gives the path
// per target, and each volume it created.
func copyDisks(h virt.Hypervisor, disks []domxml.Disk, name string) (map[string]string, []poolVolume, error) {
	paths := map[string]string{}
	var created []poolVolume
	for i, disk := range disks {
		vol, format := diskCopy(name, i, disk.Format), disk.Format
		if format == "" {
			format = "raw"
		}
		info, err := h.VolumeInfo(disk.Pool, disk.Volume)
		if err != nil {
			return nil, created, err
		}
		v, err := h.CreateVolumeFrom(disk.Pool, domxml.Volume(vol, info.Capacity, format), disk.Pool, disk.Volume)
		if err != nil {
			return nil, created, err
		}
		created = append(created, poolVolume{disk.Pool, vol})
		paths[disk.Target] = v.Path
	}
	return paths, created, nil
}

// copyNVRAM copies the NVRAM of a UEFI domain to <name>_VARS next to it,
// and adds the copy to created. libvirt's firmware autoselection refuses an
// NVRAM template in qcow2 format, so the clone gets a file of its own.
func copyNVRAM(h virt.Hypervisor, src cloneSource, name string, created []poolVolume) (string, []poolVolume, error) {
	if src.nvram == nil {
		return "", created, nil
	}
	format := src.nvramFormat
	if format == "" {
		format = "raw"
	}
	copyName := nvramCopy(name, format)
	v, err := h.CreateVolumeFrom(src.nvram.pool, domxml.Volume(copyName, 0, format), src.nvram.pool, src.nvram.name)
	if err != nil {
		return "", created, err
	}
	return v.Path, append(created, poolVolume{src.nvram.pool, copyName}), nil
}

// RemoveClone undefines the shut-off clone with its reset points, and
// deletes its own disk and NVRAM volumes. An NVRAM in a pool goes through the storage API: an
// undefine that deletes it unlinks the file behind the back of the storage
// driver, whose pool then still holds the name, and the copy of the new
// clone's NVRAM under that name fails. Only an NVRAM no pool can list goes
// with the undefine; a pool error stops the removal. A network disk stays: a
// clone of an older werft shares it with the build VM. libvirt lets a running
// domain run on after the undefine, so the volumes of a clone that started
// meanwhile stay. The error names every volume that is left.
func RemoveClone(h virt.Hypervisor, name string) error {
	d, err := inactive(h, name)
	if err != nil {
		return err
	}
	var volumes []poolVolume
	for _, disk := range domxml.WritableDisks(d) {
		if !disk.Local() {
			continue
		}
		located, err := virt.LocateDisk(h, name, disk)
		if err != nil {
			return err
		}
		volumes = append(volumes, poolVolume{located.Pool, located.Volume})
	}
	flags := virt.UndefineSnapshots
	if nv, ok := domxml.NVRAMOf(d); ok {
		pool, vol, err := virt.NVRAMVolume(h, nv.Path)
		switch {
		case err == nil:
			flags |= virt.UndefineKeepNVRAM
			volumes = append(volumes, poolVolume{pool, vol})
		case failure.Is(err, failure.NotFound):
			flags |= virt.UndefineNVRAM
		default:
			return err
		}
	}
	if err := h.UndefineDomain(name, flags); err != nil {
		return err
	}
	if _, err := h.DomainState(name); !failure.Is(err, failure.NotFound) {
		return failure.New(failure.Conflict, "%s was started while werft removed it; it runs until its shutdown, and its volumes stay; after that, %s", name, deleteHint(volumes))
	}
	var left []poolVolume
	var errs []error
	for _, v := range volumes {
		if err := h.DeleteVolume(v.pool, v.name); err != nil && !failure.Is(err, failure.NotFound) {
			left, errs = append(left, v), append(errs, err)
		}
	}
	if len(left) > 0 {
		return failure.Wrap(failure.KindOf(errs[0]), errors.Join(errs...), "%s is removed, but volumes of it are left; %s", name, deleteHint(left))
	}
	return nil
}

// Generalize boots the clone and gives it its own machine-id, SSH host keys
// and hostname, so it runs next to the build VM without a DHCP or
// known_hosts clash, then powers it off.
type Generalize struct{}

func (Generalize) Check(r *pipeline.Run) error {
	declarePassword(r)
	declareDiskPassword(r)
	return nil
}

func (Generalize) Run(r *pipeline.Run) error {
	r.Printf("Giving %s its own machine-id, SSH host keys and hostname", r.Domain)
	if err := boot(r); err != nil {
		return err
	}
	if err := waitSSH(r); err != nil {
		return err
	}
	if err := r.Root(assets.Generalize, r.Domain); err != nil {
		return failure.Wrap(failure.Failed, err, "could not generalize %s", r.Domain)
	}
	return poweroff(r)
}

// Snapshot takes a reset point of the shut-off domain. On a build VM that
// has the label already, Check asks before it is retaken.
type Snapshot struct {
	Label string
	// OnClone is set when a clone step comes before, so the domain does not
	// exist at check time and has no reset points. The clone inherits the
	// disk and NVRAM formats of the build VM, so Check guards that; Take
	// guards the clone itself.
	OnClone bool
	replace bool
}

func (s *Snapshot) Check(r *pipeline.Run) error {
	if s.OnClone {
		return resetpoint.Guard(r.H, r.BuildVM)
	}
	if err := resetpoint.Guard(r.H, r.Domain); err != nil {
		return err
	}
	exists, err := resetpoint.Has(r.H, r.Domain, s.Label)
	if err != nil || !exists {
		return err
	}
	s.replace = true
	r.Ask(fmt.Sprintf("%s already has a '%s'. It will be retaken from %s as it is now.", r.Domain, s.Label, r.Domain))
	return nil
}

func (s *Snapshot) Run(r *pipeline.Run) error {
	r.Printf("Taking the reset point '%s' of %s", s.Label, r.Domain)
	return resetpoint.Take(r.H, r.Domain, s.Label, s.replace)
}
