// Package resetpoint takes and restores the reset points of a build VM:
// native libvirt snapshots of the shut-off domain, disk and NVRAM together.
package resetpoint

import (
	"slices"

	"libvirt.org/go/libvirtxml"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/virt"
)

// Reset point labels and names werft uses.
const (
	CleanInstall  = "clean-install"
	ProvisionBase = "provision-base"
	// Clean is the reset point provision takes on the -full clone.
	Clean      = "clean"
	FullSuffix = "-full"
)

// MinLibvirt is the first libvirt that snapshots a qcow2 NVRAM with the disk.
var MinLibvirt = virt.Version{Major: 11, Minor: 4}

// Guard refuses a domain whose reset point would miss a half: a UEFI NVRAM
// that is not qcow2, a disk that is not qcow2, or a libvirt that leaves the
// NVRAM out. A copy of domain, such as its clone, has the same formats, so
// Guard of domain also guards a copy that is not made yet.
func Guard(h virt.Hypervisor, domain string) error {
	if err := checkLibvirt(h); err != nil {
		return err
	}
	text, err := h.DomainXML(domain, true)
	if err != nil {
		return err
	}
	d, err := domxml.Parse(text)
	if err != nil {
		return err
	}
	// The disks come first: migrate, which the NVRAM refusal names, refuses
	// them too.
	if err := checkFormats(d, domain); err != nil {
		return err
	}
	nv, ok := domxml.NVRAMOf(d)
	if domxml.UEFI(d) && (!ok || nv.Format != "qcow2") {
		return failure.New(failure.Unsupported, "%s keeps its UEFI variables in raw format, which a reset point leaves out; run werft migrate %s", domain, domain)
	}
	return nil
}

func checkLibvirt(h virt.Hypervisor) error {
	v, err := h.LibVersion()
	if err != nil {
		return err
	}
	if !v.AtLeast(MinLibvirt) {
		return failure.New(failure.Unsupported, "libvirt %s cannot snapshot the NVRAM; reset points need %s or later", v, MinLibvirt)
	}
	return nil
}

func checkFormats(d *libvirtxml.Domain, domain string) error {
	for _, disk := range domxml.WritableDisks(d) {
		if disk.Format != "qcow2" {
			return failure.New(failure.Unsupported, "disk %s of %s is %s, not qcow2, and cannot hold a reset point", disk.Target, domain, disk.Format)
		}
	}
	return nil
}

func Has(h virt.Hypervisor, domain, label string) (bool, error) {
	names, err := h.Snapshots(domain)
	return slices.Contains(names, label), err
}

// Take saves the shut-off domain as label. With replace an existing label is
// deleted first, since libvirt cannot overwrite one; without it an existing
// label is a conflict.
func Take(h virt.Hypervisor, domain, label string, replace bool) error {
	exists, err := CheckTake(h, domain, label, replace)
	if err != nil {
		return err
	}
	if exists {
		if err := h.DeleteSnapshot(domain, label); err != nil {
			return err
		}
	}
	return h.CreateSnapshot(domain, label, "")
}

// CheckTake fails unless Take can save the domain as label now, and reports
// whether Take deletes an existing label first.
func CheckTake(h virt.Hypervisor, domain, label string, replace bool) (exists bool, err error) {
	if err := requireShutOff(h, domain, "a reset point"); err != nil {
		return false, err
	}
	if err := Guard(h, domain); err != nil {
		return false, err
	}
	if exists, err = Has(h, domain, label); err != nil {
		return false, err
	}
	if exists && !replace {
		return true, failure.New(failure.Conflict, "%s already has a reset point '%s'; werft snapshots %s lists them, --replace retakes it", domain, label, domain)
	}
	return exists, nil
}

// Revert restores the shut-off domain to label.
func Revert(h virt.Hypervisor, domain, label string) error {
	if err := CheckRevert(h, domain, label); err != nil {
		return err
	}
	return h.RevertSnapshot(domain, label)
}

// Definition is the definition of domain that the reset point label holds, and
// that Revert brings back.
func Definition(h virt.Hypervisor, domain, label string) (*libvirtxml.Domain, error) {
	text, err := h.SnapshotXML(domain, label)
	if err != nil {
		return nil, err
	}
	var snap libvirtxml.DomainSnapshot
	if err := snap.Unmarshal(text); err != nil || snap.Domain == nil {
		return nil, failure.New(failure.Failed, "the reset point '%s' of %s holds no domain definition: %v", label, domain, err)
	}
	return snap.Domain, nil
}

// CheckRevert fails unless Revert can restore the domain to label now.
func CheckRevert(h virt.Hypervisor, domain, label string) error {
	if err := requireShutOff(h, domain, "a reset"); err != nil {
		return err
	}
	if err := Guard(h, domain); err != nil {
		return err
	}
	exists, err := Has(h, domain, label)
	if err != nil {
		return err
	}
	if !exists {
		return failure.New(failure.NotFound, "%s has no reset point '%s'; werft snapshots %s lists them", domain, label, domain)
	}
	return nil
}

func requireShutOff(h virt.Hypervisor, domain, what string) error {
	s, err := h.DomainState(domain)
	if failure.Is(err, failure.NotFound) {
		return failure.New(failure.NotFound, "unknown VM %s; werft list shows the VMs", domain)
	}
	if err != nil {
		return err
	}
	if s != virt.StateShutOff {
		return failure.New(failure.Conflict, "%s is %s; %s needs it shut off", domain, s, what)
	}
	return nil
}
