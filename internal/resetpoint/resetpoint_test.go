package resetpoint_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

func domain(nvramFormat, diskFormat string) string {
	return `<domain type='kvm'><name>vm</name><os>
<type arch='x86_64' machine='q35'>hvm</type>
<loader readonly='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE_4M.fd</loader>
<nvram format='` + nvramFormat + `'>/nvram/vm_VARS</nvram></os><devices>
<disk type='file' device='disk'><driver name='qemu' type='` + diskFormat + `'/><source file='/img/vm'/><target dev='vda'/></disk>
<disk type='file' device='cdrom'><driver name='qemu' type='raw'/><source file='/iso'/><target dev='sda'/><readonly/></disk>
</devices></domain>`
}

func fake(t *testing.T, xml string) *virttest.Fake {
	f := virttest.New()
	if _, err := f.DefineDomain(xml); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGuard(t *testing.T) {
	tests := []struct {
		name   string
		xml    string
		libver virt.Version
		want   failure.Kind
	}{
		{"qcow2 NVRAM and disk", domain("qcow2", "qcow2"), virt.Version{Major: 12}, ""},
		{"raw NVRAM", domain("raw", "qcow2"), virt.Version{Major: 12}, failure.Unsupported},
		{"raw disk", domain("qcow2", "raw"), virt.Version{Major: 12}, failure.Unsupported},
		{"old libvirt", domain("qcow2", "qcow2"), virt.Version{Major: 11, Minor: 3}, failure.Unsupported},
		{"BIOS", `<domain type='kvm'><name>vm</name><devices><disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/img'/><target dev='vda'/></disk></devices></domain>`, virt.Version{Major: 12}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := fake(t, tt.xml)
			f.Version = tt.libver
			if got := failure.KindOf(resetpoint.Guard(f, "vm")); got != tt.want {
				t.Errorf("Guard kind = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestGuardNamesMigrateOnlyWhereItHelps: migrate converts a raw NVRAM and
// refuses a raw disk, so the refusal of a raw disk must not name it.
func TestGuardNamesMigrateOnlyWhereItHelps(t *testing.T) {
	const migrate = "run werft migrate vm"
	tests := []struct {
		name, nvram, disk, want string
		migrate                 bool
	}{
		{"raw NVRAM", "raw", "qcow2", "UEFI variables in raw format", true},
		{"raw disk", "qcow2", "raw", "disk vda of vm is raw, not qcow2", false},
		{"raw NVRAM and disk", "raw", "raw", "disk vda of vm is raw, not qcow2", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := resetpoint.Guard(fake(t, domain(tt.nvram, tt.disk)), "vm")
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), migrate) != tt.migrate {
				t.Errorf("Guard = %v, want %q, migrate named %v", err, tt.want, tt.migrate)
			}
		})
	}
}

func TestTakeAndRevert(t *testing.T) {
	f := fake(t, domain("qcow2", "qcow2"))
	if err := resetpoint.Revert(f, "vm", "base"); !failure.Is(err, failure.NotFound) {
		t.Errorf("revert to a missing label = %v", err)
	}
	if err := resetpoint.Take(f, "vm", "base", false); err != nil {
		t.Fatal(err)
	}
	if err := resetpoint.Take(f, "vm", "base", false); !failure.Is(err, failure.Conflict) {
		t.Errorf("retake without replace = %v", err)
	}
	if err := resetpoint.Take(f, "vm", "base", true); err != nil {
		t.Errorf("retake with replace = %v", err)
	}
	if err := resetpoint.Revert(f, "vm", "base"); err != nil {
		t.Error(err)
	}
	if err := f.StartDomain("vm"); err != nil {
		t.Fatal(err)
	}
	if err := resetpoint.Revert(f, "vm", "base"); !failure.Is(err, failure.Conflict) {
		t.Errorf("revert of a running domain = %v", err)
	}
	if err := resetpoint.Take(f, "vm", "other", false); !failure.Is(err, failure.Conflict) {
		t.Errorf("snapshot of a running domain = %v", err)
	}
}

func TestLegacy(t *testing.T) {
	dir := t.TempDir()
	f := fake(t, strings.Replace(domain("raw", "qcow2"), "/nvram/", dir+"/", 1))
	if labels, err := resetpoint.Legacy(f, "vm"); err != nil || labels != nil {
		t.Errorf("no reset points: %q, %v", labels, err)
	}
	for _, name := range []string{"vm_VARS", "vm_VARS.clean-install.bak", "vm_VARS.full.bak", "vm_VARS.bak", "vm_VARS2.x.bak", "other_VARS.clean.bak"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	labels, err := resetpoint.Legacy(f, "vm")
	if err != nil || !slices.Equal(labels, []string{"clean-install", "full"}) {
		t.Errorf("labels = %q, %v", labels, err)
	}

	missing := fake(t, domain("raw", "qcow2"))
	if labels, err := resetpoint.Legacy(missing, "vm"); err != nil || labels != nil {
		t.Errorf("NVRAM directory that does not exist: %q, %v", labels, err)
	}
	bios := fake(t, `<domain type='kvm'><name>vm</name></domain>`)
	if labels, err := resetpoint.Legacy(bios, "vm"); err != nil || labels != nil {
		t.Errorf("BIOS domain: %q, %v", labels, err)
	}
	if _, err := resetpoint.Legacy(bios, "none"); !failure.Is(err, failure.NotFound) {
		t.Errorf("unknown domain = %v", err)
	}
}

// vm finds a libvirt snapshot with its qemu-img and takes one of its own
// next to it, with a .bak copy of the qcow2 NVRAM. werft cannot see the
// qemu-img snapshot through libvirt, so the .bak gives it away.
func TestGuardRefusesAResetPointOfVMAfterMigration(t *testing.T) {
	dir := t.TempDir()
	f := fake(t, strings.Replace(domain("qcow2", "qcow2"), "/nvram/", dir+"/", 1))
	if err := resetpoint.Guard(f, "vm"); err != nil {
		t.Fatalf("migrated domain: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vm_VARS.later.bak"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := resetpoint.Guard(f, "vm")
	if !failure.Is(err, failure.Unsupported) || !strings.Contains(err.Error(), "vm took the reset points later of vm after its migration") {
		t.Errorf("err = %v", err)
	}
	if err := resetpoint.GuardCopy(f, "vm"); err != nil {
		t.Errorf("a copy holds no vm reset point, but GuardCopy = %v", err)
	}
}
