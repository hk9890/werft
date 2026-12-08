package resetpoint

import (
	"libvirt.org/go/libvirtxml"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/virt"
)

// Migration converts the UEFI variables of a shut-off build VM from raw to
// qcow2, so that a reset point holds them with the disk. The VM keeps its
// current disk and variables, and has no reset point after.
type Migration struct {
	Domain string

	def       *libvirtxml.Domain
	nvramPath string
	// nvramPool is empty while no pool lists the NVRAM; Run makes one.
	nvramPool string
	rawNVRAM  string
}

// PlanMigration checks that the shut-off domain can move its UEFI variables
// to qcow2. It changes nothing: when no pool lists the NVRAM in
// virt.NVRAMDir, Run makes the pool.
func PlanMigration(h virt.Hypervisor, domain string) (*Migration, error) {
	if err := requireShutOff(h, domain, "a migration"); err != nil {
		return nil, err
	}
	v, err := h.LibVersion()
	if err != nil {
		return nil, err
	}
	if !v.AtLeast(MinLibvirt) {
		return nil, failure.New(failure.Unsupported, "libvirt %s cannot snapshot the NVRAM; native reset points need %s or later", v, MinLibvirt)
	}
	text, err := h.DomainXML(domain, true)
	if err != nil {
		return nil, err
	}
	d, err := domxml.Parse(text)
	if err != nil {
		return nil, err
	}
	nv, ok := domxml.NVRAMOf(d)
	if !domxml.UEFI(d) || !ok || nv.Path == "" {
		return nil, failure.New(failure.Unsupported, "%s has no UEFI NVRAM; there is nothing to migrate", domain)
	}
	if err := checkDisks(d, domain); err != nil {
		return nil, err
	}
	if nv.Format == "qcow2" {
		return nil, failure.New(failure.Conflict, "%s keeps its UEFI variables in qcow2; nothing to migrate", domain)
	}
	if l, _ := domxml.LoaderOf(d); l.Path == "" {
		return nil, failure.New(failure.Unsupported, "%s names no loader file; a qcow2 NVRAM needs one, because firmware autoselection knows only raw NVRAM", domain)
	}
	m := &Migration{Domain: domain, def: d, nvramPath: nv.Path}
	if m.nvramPool, m.rawNVRAM, err = virt.FindNVRAM(h, nv.Path); err != nil {
		return nil, failure.Wrap(failure.Unsupported, err, "the NVRAM %s of %s is in no storage pool, and werft changes files only through one", nv.Path, domain)
	}
	return m, nil
}

// checkDisks refuses a domain without a writable qcow2 disk to hold a reset
// point.
func checkDisks(d *libvirtxml.Domain, domain string) error {
	writable := 0
	for _, disk := range domxml.Disks(d) {
		if disk.Device != "disk" || disk.Shared {
			continue
		}
		if disk.Format != "qcow2" {
			return failure.New(failure.Unsupported, "disk %s of %s is %s, not qcow2, and cannot hold a reset point", disk.Target, domain, disk.Format)
		}
		writable++
	}
	if writable == 0 {
		return failure.New(failure.Unsupported, "%s has no writable disk", domain)
	}
	return nil
}

// QCOW2NVRAM is the volume of the new NVRAM, next to the raw one.
func (m *Migration) QCOW2NVRAM() string { return m.Domain + "_VARS.qcow2" }

// Run carries out the migration. progress gets a line per step.
func (m *Migration) Run(h virt.Hypervisor, progress func(format string, args ...any)) error {
	if m.nvramPool == "" {
		var err error
		if m.nvramPool, _, err = virt.NVRAMVolume(h, m.nvramPath); err != nil {
			return failure.Wrap(failure.KindOf(err), err, "the NVRAM %s of %s is in no storage pool, and werft changes files only through one", m.nvramPath, m.Domain)
		}
	}
	progress("Moving the UEFI variables of %s to %s", m.Domain, m.QCOW2NVRAM())
	if err := m.convert(h); err != nil {
		return err
	}
	if err := deleteVolume(h, m.nvramPool, m.rawNVRAM); err != nil {
		return failure.Wrap(failure.KindOf(err), err, "%s is migrated; delete its old NVRAM with: virsh -c qemu:///system vol-delete --pool %s %s", m.Domain, m.nvramPool, m.rawNVRAM)
	}
	return nil
}

func deleteVolume(h virt.Hypervisor, pool, name string) error {
	if err := h.DeleteVolume(pool, name); err != nil && !failure.Is(err, failure.NotFound) {
		return err
	}
	return nil
}

// convert fills a qcow2 NVRAM from the raw one and redefines the domain on
// it. Until the redefine the domain keeps its raw NVRAM, and a new run
// starts again.
func (m *Migration) convert(h virt.Hypervisor) error {
	if err := deleteVolume(h, m.nvramPool, m.QCOW2NVRAM()); err != nil {
		return err
	}
	v, err := h.CreateVolumeFrom(m.nvramPool, domxml.Volume(m.QCOW2NVRAM(), 0, "qcow2"), m.nvramPool, m.rawNVRAM)
	if err != nil {
		return err
	}
	if err := m.redefine(h, v.Path); err != nil {
		_ = h.DeleteVolume(m.nvramPool, m.QCOW2NVRAM())
		return failure.Wrap(failure.KindOf(err), err, "%s keeps its raw NVRAM", m.Domain)
	}
	return nil
}

func (m *Migration) redefine(h virt.Hypervisor, nvram string) error {
	if err := domxml.QCOW2NVRAM(m.def, nvram); err != nil {
		return err
	}
	text, err := m.def.Marshal()
	if err != nil {
		return err
	}
	_, err = h.DefineDomain(text)
	return err
}
