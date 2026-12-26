package resetpoint_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

// rawVM is a build VM with firmware autoselection, the loader libvirt
// picked, a raw NVRAM in the nvram pool, a qcow2 disk in the default pool,
// and an installer ISO.
func rawVM(name string) string {
	return `<domain type='kvm'><name>` + name + `</name><os firmware='efi'>
<type arch='x86_64' machine='q35'>hvm</type>
<firmware><feature enabled='yes' name='secure-boot'/></firmware>
<loader readonly='yes' secure='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE_4M.ms.fd</loader>
<nvram template='/usr/share/OVMF/OVMF_VARS_4M.ms.fd' templateFormat='raw' format='raw'>/nvram/` + name + `_VARS.fd</nvram></os><devices>
<disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/img/` + name + `.qcow2'/><target dev='vda'/></disk>
<disk type='file' device='cdrom'><driver name='qemu' type='raw'/><source file='/iso'/><target dev='sda'/><readonly/></disk>
</devices></domain>`
}

type rawHost struct {
	t *testing.T
	f *virttest.Fake
}

// newRawHost has the build VM name of rawVM, its disk and raw NVRAM.
func newRawHost(t *testing.T, name string) *rawHost {
	t.Helper()
	rh := &rawHost{t: t, f: virttest.New()}
	for pool, path := range map[string]string{"default": "/img", "nvram": "/nvram"} {
		rh.must(virt.EnsurePool(rh.f, pool, path))
	}
	rh.volume("default", name+".qcow2", "disk now")
	rh.volume("nvram", name+"_VARS.fd", "vars now")
	_, err := rh.f.DefineDomain(rawVM(name))
	rh.must(err)
	return rh
}

func (rh *rawHost) must(err error) {
	rh.t.Helper()
	if err != nil {
		rh.t.Fatal(err)
	}
}

func (rh *rawHost) volume(pool, name, data string) {
	rh.t.Helper()
	_, err := rh.f.CreateVolume(pool, "<volume><name>"+name+"</name><capacity unit='G'>20</capacity></volume>")
	rh.must(err)
	rh.must(rh.f.UploadVolume(pool, name, strings.NewReader(data), uint64(len(data))))
}

func (rh *rawHost) migrate(domain string) (*resetpoint.Migration, error) {
	m, err := resetpoint.PlanMigration(rh.f, domain)
	if err != nil {
		return nil, err
	}
	return m, m.Run(rh.f, func(string, ...any) {})
}

func (rh *rawHost) volumes(pool string) []string {
	rh.t.Helper()
	names, err := rh.f.Volumes(pool)
	rh.must(err)
	return names
}

func (rh *rawHost) data(pool, name string) string {
	d, _ := rh.f.VolumeData(pool, name)
	return string(d)
}

// assertMigrated checks that vm has its current disk and UEFI variables,
// the variables in qcow2, and no reset point.
func (rh *rawHost) assertMigrated() {
	t := rh.t
	t.Helper()
	if names, err := rh.f.Snapshots("vm"); err != nil || len(names) != 0 {
		t.Errorf("snapshots = %q, %v; want none", names, err)
	}
	if err := resetpoint.Guard(rh.f, "vm"); err != nil {
		t.Errorf("guard after migration: %v", err)
	}
	text, err := rh.f.DomainXML("vm", true)
	rh.must(err)
	d, err := domxml.Parse(text)
	rh.must(err)
	nv, _ := domxml.NVRAMOf(d)
	l, _ := domxml.LoaderOf(d)
	if nv != (domxml.NVRAM{Path: "/nvram/vm_VARS.qcow2", Format: "qcow2"}) || l.Path != "/usr/share/OVMF/OVMF_CODE_4M.ms.fd" || d.OS.Firmware != "" {
		t.Errorf("domain NVRAM %+v, loader %+v, firmware %q", nv, l, d.OS.Firmware)
	}
	if got := rh.volumes("nvram"); !slices.Equal(got, []string{"vm_VARS.qcow2"}) || rh.data("nvram", "vm_VARS.qcow2") != "vars now" {
		t.Errorf("nvram pool = %q, want only the current NVRAM in qcow2", got)
	}
	if got := rh.data("default", "vm.qcow2"); got != "disk now" {
		t.Errorf("disk holds %q, want its current state", got)
	}
}

func TestMigrate(t *testing.T) {
	rh := newRawHost(t, "vm")
	since := len(rh.f.Calls())
	if _, err := rh.migrate("vm"); err != nil {
		t.Fatal(err)
	}
	rh.assertMigrated()

	calls := rh.f.Calls()[since:]
	order := []string{
		"CreateVolumeFrom nvram vm_VARS.qcow2 nvram vm_VARS.fd",
		"DefineDomain vm",
		"DeleteVolume nvram vm_VARS.fd",
	}
	rest := calls
	for _, call := range order {
		i := slices.Index(rest, call)
		if i < 0 {
			t.Fatalf("%q is missing or out of order in %q", call, calls)
		}
		rest = rest[i+1:]
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "RevertSnapshot ") || strings.HasPrefix(call, "CreateSnapshot ") {
			t.Errorf("migration called %q", call)
		}
	}

	if _, err := rh.migrate("vm"); !failure.Is(err, failure.Conflict) {
		t.Errorf("second migration = %v, want conflict", err)
	}
}

// TestMigrateNamesTheDeleteOfTheRawNVRAM fails the last step: the domain is
// migrated, and the error names the command that deletes the raw NVRAM.
func TestMigrateNamesTheDeleteOfTheRawNVRAM(t *testing.T) {
	rh := newRawHost(t, "vm")
	rh.f.FailOn("DeleteVolume nvram vm_VARS.fd", errors.New("boom"))
	if _, err := rh.migrate("vm"); err == nil || !strings.Contains(err.Error(), "vol-delete --pool nvram vm_VARS.fd") {
		t.Errorf("migrate with a failing delete of the raw NVRAM = %v", err)
	}
	if err := resetpoint.Guard(rh.f, "vm"); err != nil {
		t.Errorf("guard = %v; the domain is migrated", err)
	}
}

// TestMigrateFinishesAfterAFailure stops a migration at each step before
// the redefine, and checks that the next run ends where an uninterrupted
// one does.
func TestMigrateFinishesAfterAFailure(t *testing.T) {
	for _, step := range []string{"CreateVolumeFrom nvram vm_VARS.qcow2", "DefineDomain vm"} {
		t.Run(step, func(t *testing.T) {
			rh := newRawHost(t, "vm")
			boom := errors.New("boom")
			rh.f.FailOn(step, boom)
			if _, err := rh.migrate("vm"); !errors.Is(err, boom) {
				t.Fatalf("migrate with %s failing = %v", step, err)
			}
			rh.f.FailOn(step, nil)
			if _, err := rh.migrate("vm"); err != nil {
				t.Fatalf("second migrate: %v", err)
			}
			rh.assertMigrated()
		})
	}
}

// changes are the calls that change something. A refusal makes none of
// them.
var changes = []string{"RevertSnapshot", "DeleteSnapshot", "CreateSnapshot", "CreateVolume", "CreateVolumeFrom", "DeleteVolume", "DefineDomain", "UploadVolume"}

func assertNoChange(t *testing.T, f *virttest.Fake, since int) {
	t.Helper()
	for _, call := range f.Calls()[since:] {
		if slices.Contains(changes, strings.Fields(call)[0]) {
			t.Errorf("a refusal called %q", call)
		}
	}
}

func TestMigrateRefusesBeforeAnyChange(t *testing.T) {
	tests := []struct {
		name   string
		domain string
		setup  func(rh *rawHost)
		want   failure.Kind
	}{
		{"unknown domain", "none", func(*rawHost) {}, failure.NotFound},
		{"running", "vm", func(rh *rawHost) { rh.must(rh.f.StartDomain("vm")) }, failure.Conflict},
		{"old libvirt", "vm", func(rh *rawHost) { rh.f.Version = virt.Version{Major: 11, Minor: 3} }, failure.Unsupported},
		{"BIOS", "bios", func(rh *rawHost) {
			_, err := rh.f.DefineDomain(`<domain type='kvm'><name>bios</name><devices><disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/img/vm.qcow2'/><target dev='vda'/></disk></devices></domain>`)
			rh.must(err)
		}, failure.Unsupported},
		{"raw disk", "raw", func(rh *rawHost) {
			rh.redefine("raw", "type='qcow2'/><source file='/img/", "type='raw'/><source file='/img/")
		}, failure.Unsupported},
		{"no loader path", "auto", func(rh *rawHost) {
			rh.redefine("auto", "<loader readonly='yes' secure='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE_4M.ms.fd</loader>", "")
		}, failure.Unsupported},
		{"NVRAM in no pool", "vm", func(rh *rawHost) { rh.must(rh.f.DeleteVolume("nvram", "vm_VARS.fd")) }, failure.NotFound},
		{"lost connection", "vm", func(rh *rawHost) {
			rh.f.FailOn("VolumeByPath", failure.New(failure.Failed, "lost the connection to libvirt"))
		}, failure.Failed},
		{"qcow2 NVRAM", "native", func(rh *rawHost) {
			rh.redefine("native", "format='raw'>", "format='qcow2'>")
		}, failure.Conflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rh := newRawHost(t, "vm")
			tt.setup(rh)
			since := len(rh.f.Calls())
			m, err := rh.migrate(tt.domain)
			if !failure.Is(err, tt.want) || m != nil {
				t.Errorf("migrate = %+v, %v; want kind %s", m, err, tt.want)
			}
			assertNoChange(t, rh.f, since)
		})
	}
}

// redefine defines a second domain name from vm with old replaced by new.
func (rh *rawHost) redefine(name, old, new string) {
	rh.t.Helper()
	text := strings.ReplaceAll(rawVM("vm"), "<name>vm</name>", "<name>"+name+"</name>")
	if !strings.Contains(text, old) {
		rh.t.Fatalf("%q is not in the domain XML", old)
	}
	_, err := rh.f.DefineDomain(strings.Replace(text, old, new, 1))
	rh.must(err)
}

func TestMigrateKeepsRawNVRAMWhenTheRedefineFails(t *testing.T) {
	rh := newRawHost(t, "vm")
	rh.f.FailOn("DefineDomain vm", errors.New("boom"))
	if _, err := rh.migrate("vm"); err == nil || !strings.Contains(err.Error(), "keeps its raw NVRAM") {
		t.Fatalf("migrate = %v", err)
	}
	if got := rh.volumes("nvram"); slices.Contains(got, "vm_VARS.qcow2") {
		t.Errorf("nvram pool = %q; the qcow2 NVRAM of the failed redefine stays", got)
	}
	if err := resetpoint.Guard(rh.f, "vm"); !failure.Is(err, failure.Unsupported) {
		t.Errorf("guard = %v; the domain must keep its raw NVRAM", err)
	}
}

// unlistedNVRAM is a host where the raw NVRAM of vm lies in virt.NVRAMDir
// and a pool lists it only after a refresh.
type unlistedNVRAM struct{ *virttest.Fake }

func (h unlistedNVRAM) RefreshPool(name string) error {
	if err := h.Fake.RefreshPool(name); err != nil {
		return err
	}
	if _, err := h.VolumePath(name, "werft-unit-vm_VARS.fd"); err == nil {
		return nil
	}
	_, err := h.CreateVolume(name, "<volume><name>werft-unit-vm_VARS.fd</name><capacity>1</capacity></volume>")
	return err
}

// TestMigrateMakesTheNVRAMPoolOnlyInRun plans a migration of a domain whose
// NVRAM no pool lists: the plan changes nothing, and Run makes the pool.
func TestMigrateMakesTheNVRAMPoolOnlyInRun(t *testing.T) {
	h := unlistedNVRAM{virttest.New()}
	if err := virt.EnsurePool(h, "default", "/img"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateVolume("default", "<volume><name>werft-unit-vm.qcow2</name><capacity>1</capacity></volume>"); err != nil {
		t.Fatal(err)
	}
	xml := strings.Replace(rawVM("werft-unit-vm"), "/nvram/", virt.NVRAMDir+"/", 1)
	if _, err := h.DefineDomain(xml); err != nil {
		t.Fatal(err)
	}
	since := len(h.Calls())
	m, err := resetpoint.PlanMigration(h, "werft-unit-vm")
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range h.Calls()[since:] {
		if strings.HasPrefix(call, "DefinePool") || strings.HasPrefix(call, "RefreshPool") {
			t.Errorf("the plan called %s", call)
		}
	}
	if err := m.Run(h, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if names, err := h.Volumes(virt.NVRAMPool); err != nil || !slices.Equal(names, []string{"werft-unit-vm_VARS.qcow2"}) {
		t.Errorf("nvram pool = %q, %v", names, err)
	}
}
