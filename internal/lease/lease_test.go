package lease_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/image"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

func TestStart(t *testing.T) {
	f := world(t)
	sh := &shell{up: true}
	e := env(t, f, sh)
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)

	dir := e.Dir.Lease(l.ID)
	if l.Domain != "werft-vm-plain-"+l.ID || l.Stock != "vm-plain-20261102" || l.Owner != "agent" || l.User != "tester" ||
		l.Address != "vsock/3" || l.Key != filepath.Join(dir, "id_ed25519") || l.SSHConfig != filepath.Join(dir, "ssh_config") ||
		l.SSH != "ssh -F "+l.SSHConfig+" "+l.ID || l.Expiry != e.Now().Add(lease.Lifetime) {
		t.Errorf("lease = %+v", l)
	}
	if len(sh.logins) != 1 || sh.logins[0] != "tester@"+l.ID || sh.config != l.SSHConfig {
		t.Errorf("logins %v with %s, want tester@%s with %s", sh.logins, sh.config, l.ID, l.SSHConfig)
	}
	config, err := os.ReadFile(l.SSHConfig)
	must(t, err)
	for _, line := range []string{"Host " + l.ID, "HostName vsock/3", "User tester", "IdentityFile \"" + l.Key + "\""} {
		if !strings.Contains(string(config), line) {
			t.Errorf("ssh_config lacks %q:\n%s", line, config)
		}
	}
	if s, _ := f.DomainState(l.Domain); s != virt.StateRunning {
		t.Errorf("%s is %v, want running", l.Domain, s)
	}
	if meta, err := f.DomainMetadata(l.Domain, lease.Namespace); err != nil ||
		!strings.Contains(meta, "<werft:owner>agent</werft:owner>") || !strings.Contains(meta, "<werft:expiry>2026-11-03T14:00:00Z</werft:expiry>") ||
		!strings.Contains(meta, "<werft:stock>vm-plain-20261102</werft:stock>") || !strings.Contains(meta, "<werft:state>"+string(e.Dir)+"</werft:state>") {
		t.Errorf("metadata = %q, %v", meta, err)
	}

	text, err := f.DomainXML(l.Domain, true)
	must(t, err)
	d, err := domxml.Parse(text)
	must(t, err)
	if disks := domxml.Disks(d); len(disks) != 1 || disks[0].Source != "/werft/"+l.Domain+".qcow2" {
		t.Errorf("disks = %+v, want the overlay alone", disks)
	}
	if nv, _ := domxml.NVRAMOf(d); nv.Path != "" || nv.Template != "/werft/vm-plain-20261102_VARS.qcow2" || nv.TemplateFormat != "qcow2" || nv.Format != "qcow2" {
		t.Errorf("NVRAM = %+v, want a qcow2 one from the stock vars", nv)
	}
	if d.OS.Firmware != "" || d.Title != "" || strings.Contains(text, "52:54:00:00:00:01") {
		t.Errorf("the lease keeps firmware autoselection, the title or the MAC of the stock definition:\n%s", text)
	}
	creds := map[string]string{}
	for _, entry := range d.SysInfo[0].SMBIOS.OEMStrings.Entry {
		name, value, _ := strings.Cut(strings.TrimPrefix(entry, "io.systemd.credential.binary:"), "=")
		data, err := base64.StdEncoding.DecodeString(value)
		must(t, err)
		creds[name] = string(data)
	}
	if creds["system.hostname"] != l.Domain || len(creds["system.machine_id"]) != 32 ||
		creds["ssh.ephemeral-authorized_keys-all"] != "ssh-ed25519 AAAAlease werft\n" ||
		creds["werft.ssh.authorized_keys"] != "\nssh-ed25519 AAAAlease werft\n" ||
		!strings.Contains(creds["tmpfiles.extra"], "w+^ /home/tester/.ssh/authorized_keys - - - - werft.ssh.authorized_keys") ||
		creds["systemd.unit-dropin.systemd-tmpfiles-setup.service"] != "[Service]\nImportCredential=werft.*\n" {
		t.Errorf("credentials = %q", creds)
	}
}

// TestStartWithoutADefinitionNamesTheRemedy: the -full build VM is gone after
// its seal, so the full tier needs a provision before the new seal.
func TestStartWithoutADefinitionNamesTheRemedy(t *testing.T) {
	plain, full := record(), record()
	full.Tier, full.Source = image.Full, "vm-full"
	for want, rec := range map[string]image.Record{
		"leases; seal vm again": plain,
		"leases; seal vm-full again; when it is gone, werft provision vm makes it": full,
	} {
		rec.Domain = ""
		_, err := lease.Start(env(t, world(t), &shell{up: true}), rec, lease.Options{Owner: "agent"})
		if !failure.Is(err, failure.Unsupported) || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("Start of the %s tier = %v, want unsupported that ends with %q", rec.Tier, err, want)
		}
	}
}

// TestStartWithOptions: memory and vCPUs reach the domain definition, and
// the lifetime reaches the expiry and its metadata.
func TestStartWithOptions(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent", Memory: 3 << 30, CPUs: 4, Lifetime: 90 * time.Minute})
	must(t, err)
	if l.Expiry != e.Now().Add(90*time.Minute) {
		t.Errorf("expiry = %v, want 90 minutes after %v", l.Expiry, e.Now())
	}
	if meta, _ := f.DomainMetadata(l.Domain, lease.Namespace); !strings.Contains(meta, "<werft:expiry>2026-11-03T11:30:00Z</werft:expiry>") {
		t.Errorf("metadata = %q, want the expiry 90 minutes on", meta)
	}
	text, err := f.DomainXML(l.Domain, false)
	must(t, err)
	d, err := domxml.Parse(text)
	must(t, err)
	if n, err := domxml.Memory(d); err != nil || n != 3<<30 {
		t.Errorf("memory = %d, %v; want 3 GiB", n, err)
	}
	if d.VCPU == nil || d.VCPU.Value != 4 {
		t.Errorf("vcpu = %+v, want 4", d.VCPU)
	}
}

// TestStartDefaultMemory: without Options.Memory, a lease has the memory of
// its stock definition, at most lease.Memory. A definition that cannot be
// resized keeps its memory. Control: Options.Memory gives more than
// lease.Memory.
func TestStartDefaultMemory(t *testing.T) {
	const small = "<memory unit='MiB'>1024</memory>"
	for _, tt := range []struct {
		name, memory string
		asked, want  uint64
	}{
		{"a smaller stock definition", small, 0, 1 << 30},
		{"a larger stock definition", "<memory unit='GiB'>8</memory><currentMemory unit='GiB'>8</currentMemory>", 0, lease.Memory},
		{"a stock definition with maxMemory", "<maxMemory slots='2' unit='GiB'>16</maxMemory><memory unit='GiB'>8</memory>", 0, 8 << 30},
		{"control: more memory asked", "<memory unit='GiB'>8</memory>", 6 << 30, 6 << 30},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := world(t)
			rec := record()
			if !strings.Contains(rec.Domain, small) {
				t.Fatalf("the stock definition lacks %s", small)
			}
			rec.Domain = strings.Replace(rec.Domain, small, tt.memory, 1)
			l, err := lease.Start(env(t, f, &shell{up: true}), rec, lease.Options{Owner: "agent", Memory: tt.asked})
			must(t, err)
			text, err := f.DomainXML(l.Domain, false)
			must(t, err)
			d, err := domxml.Parse(text)
			must(t, err)
			if n, err := domxml.Memory(d); err != nil || n != tt.want {
				t.Errorf("memory = %d, %v; want %d", n, err, tt.want)
			}
			if c := d.CurrentMemory; c != nil && uint64(c.Value)<<10 != tt.want {
				t.Errorf("current memory = %d %s, want %d bytes", c.Value, c.Unit, tt.want)
			}
		})
	}
}

// TestStartAdmitsTheRequestedMemory: admission counts the memory of
// Options, not that of the stock definition. Control: the same host admits
// a lease with the memory of the stock definition.
func TestStartAdmitsTheRequestedMemory(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.MaxVMMemory = 2<<30 - 1
	_, err := lease.Start(e, record(), lease.Options{Owner: "agent", Memory: 2 << 30})
	if !failure.Is(err, failure.NoCapacity) || !strings.Contains(err.Error(), "lease needs 2048 MiB") {
		t.Fatalf("Start with 2 GiB = %v, want no_capacity for 2048 MiB", err)
	}
	if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); err != nil {
		t.Errorf("control: Start with the 1 GiB of the stock definition = %v", err)
	}
}

// TestStartOverDHCP: a guest before systemd 256 has no SSH over vsock, so
// the lease waits for the DHCP lease of its MAC.
func TestStartOverDHCP(t *testing.T) {
	f := world(t)
	rec := record()
	rec.Systemd = 255
	e := env(t, f, &shell{up: true})
	started := false
	e.Sleep = func(time.Duration) {
		if !started {
			started = true
			names, _ := f.Domains()
			text, _ := f.DomainXML(names[0].Name, true)
			d, _ := domxml.Parse(text)
			f.AddDHCPLease("default", virt.DHCPLease{MAC: domxml.Interfaces(d)[0].MAC, IP: "192.168.122.40"})
		}
	}
	l, err := lease.Start(e, rec, lease.Options{Owner: "agent"})
	must(t, err)
	if l.Address != "192.168.122.40" {
		t.Errorf("address = %s", l.Address)
	}
	config, _ := os.ReadFile(l.SSHConfig)
	if !strings.Contains(string(config), "HostName 192.168.122.40") || strings.Contains(string(config), "ProxyCommand") {
		t.Errorf("ssh_config:\n%s", config)
	}
	text, err := f.DomainXML(l.Domain, true)
	must(t, err)
	if strings.Contains(text, "<vsock") {
		t.Errorf("a systemd 255 lease has a vsock device:\n%s", text)
	}
	creds := virttest.CredentialsOf(t, text)
	if len(creds) != 2 || len(creds["system.machine_id"]) != 32 {
		t.Fatalf("credentials = %q, want system.machine_id and tmpfiles.extra", creds)
	}
	encode := base64.StdEncoding.EncodeToString
	want := strings.Join([]string{
		"f~ /etc/hostname 0644 root root - " + encode([]byte(l.Domain+"\n")),
		"w~ /proc/sys/kernel/hostname - - - - " + encode([]byte(l.Domain)),
		"w+~ /etc/hosts - - - - " + encode([]byte("\n127.0.1.1\t"+l.Domain+"\n")),
		"d /home/tester/.ssh 0700 tester tester -",
		"f /home/tester/.ssh/authorized_keys 0600 tester tester -",
		"w+~ /home/tester/.ssh/authorized_keys - - - - " + encode([]byte("\nssh-ed25519 AAAAlease werft\n")),
	}, "\n") + "\n"
	if creds["tmpfiles.extra"] != want {
		t.Errorf("tmpfiles.extra =\n%s\nwant\n%s", creds["tmpfiles.extra"], want)
	}
}

// TestStartKeepsTheCredentialsAt259 pins the credentials of a guest with SSH
// over vsock.
func TestStartKeepsTheCredentialsAt259(t *testing.T) {
	f := world(t)
	l, err := lease.Start(env(t, f, &shell{up: true}), record(), lease.Options{Owner: "agent"})
	must(t, err)
	text, err := f.DomainXML(l.Domain, true)
	must(t, err)
	if !strings.Contains(text, "<vsock") {
		t.Errorf("the lease has no vsock device:\n%s", text)
	}
	creds := virttest.CredentialsOf(t, text)
	if len(creds["system.machine_id"]) != 32 {
		t.Errorf("machine-id = %q", creds["system.machine_id"])
	}
	delete(creds, "system.machine_id")
	want := map[string]string{
		"system.hostname":                   l.Domain,
		"ssh.ephemeral-authorized_keys-all": "ssh-ed25519 AAAAlease werft\n",
		"werft.ssh.authorized_keys":         "\nssh-ed25519 AAAAlease werft\n",
		"tmpfiles.extra": "d /home/tester/.ssh 0700 tester tester -\n" +
			"f /home/tester/.ssh/authorized_keys 0600 tester tester -\n" +
			"w+^ /home/tester/.ssh/authorized_keys - - - - werft.ssh.authorized_keys\n",
		"systemd.unit-dropin.systemd-tmpfiles-setup.service": "[Service]\nImportCredential=werft.*\n",
	}
	if len(creds) != len(want) {
		t.Errorf("credentials = %q, want %q", creds, want)
	}
	for name, value := range want {
		if creds[name] != value {
			t.Errorf("%s = %q, want %q", name, creds[name], value)
		}
	}
}

func TestStartFailsAndReleases(t *testing.T) {
	tests := []struct {
		name string
		fail string
		up   bool
		want failure.Kind
	}{
		{"no SSH", "", false, failure.Timeout},
		{"start", "StartDomain", true, failure.Failed},
		{"define", "DefineDomain", true, failure.Conflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := world(t)
			if tt.fail != "" {
				f.FailOn(tt.fail, failure.New(tt.want, "injected"))
			}
			e := env(t, f, &shell{up: tt.up})
			if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); !failure.Is(err, tt.want) {
				t.Fatalf("Start = %v, want kind %s", err, tt.want)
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
		})
	}
}

// domainOf is a domain definition with mem of memory, with werft lease
// metadata when lease is set.
func domainOf(name, mem string, lease bool) string {
	meta := ""
	if lease {
		meta = "<metadata><werft:lease xmlns:werft='https://github.com/hk9890/werft/lease'><werft:owner>other</werft:owner></werft:lease></metadata>"
	}
	return "<domain type='kvm'><name>" + name + "</name><memory unit='MiB'>" + mem + "</memory>" + meta + "</domain>"
}

// TestStartAdmits: a lease that would take the memory of every running
// domain and every lease domain over MaxVMMemory fails with no_capacity and
// changes nothing; so does a lease on a full pool. Without MaxVMMemory, the
// limit is the host memory less HostReserve, and it is never more than the
// host has. Controls: a shut-off domain that is no lease holds no memory,
// and a lease that reaches exactly the limit starts. The checks and the
// define run under the global lock.
func TestStartAdmits(t *testing.T) {
	const host = 32 << 30
	const need = 1 << 30 // the memory of stockDomain
	define := func(name, mem string, lease, start bool) func(*testing.T, *virttest.Fake) {
		return func(t *testing.T, f *virttest.Fake) {
			_, err := f.DefineDomain(domainOf(name, mem, lease))
			must(t, err)
			if start {
				must(t, f.StartDomain(name))
			}
		}
	}
	tests := []struct {
		name      string
		total     uint64
		max       uint64
		pool      uint64
		setup     func(*testing.T, *virttest.Fake)
		wantError bool
	}{
		{"over the limit", host, need - 1, 100 << 30, nil, true},
		{"a limit above the host memory", need - 1, host, 100 << 30, nil, true},
		{"no limit set, into the reserve", lease.HostReserve + need - 1, 0, 100 << 30, nil, true},
		{"no limit set, less than the reserve", lease.HostReserve - 1, 0, 100 << 30, nil, true},
		{"a running domain counts", host, need + 2<<30 - 1, 100 << 30, define("build", "2048", false, true), true},
		{"a lease defined but not started counts", host, need + 2<<30 - 1, 100 << 30, define("werft-vm-plain-other1", "2048", true, false), true},
		{"pool full", host, need, lease.MinPoolFree - 1, nil, true},
		{"control: a shut-off domain holds nothing", host, need, 100 << 30, define("build", "2048", false, false), false},
		{"control: exactly the limit", host, need, 100 << 30, nil, false},
		{"control: no limit set, exactly the reserve left", lease.HostReserve + need, 0, 100 << 30, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := world(t)
			f.TotalMemory = tt.total
			f.SetPoolCapacity("werft", tt.pool)
			if tt.setup != nil {
				tt.setup(t, f)
			}
			e := env(t, f, &shell{up: true})
			e.MaxVMMemory = tt.max
			if tt.name == "pool full" {
				e.OnMemoryPressure = func(_, _ *os.File) error { t.Error("a full pool reported memory pressure"); return nil }
			}
			var locked []string
			e.Global = func() (func(), error) {
				start := len(f.Calls())
				return func() { locked = f.Calls()[start:] }, nil
			}
			before := len(f.Calls())
			_, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
			if !tt.wantError {
				must(t, err)
				for _, call := range []string{"HostTotalMemory", "Domains", "PoolInfo werft", "DefineDomain"} {
					if !slices.ContainsFunc(locked, func(c string) bool { return strings.HasPrefix(c, call) }) {
						t.Errorf("%s ran outside the global lock; under it: %v", call, locked)
					}
				}
				return
			}
			if !failure.Is(err, failure.NoCapacity) || !strings.Contains(err.Error(), "no capacity") {
				t.Fatalf("Start = %v, want kind no_capacity", err)
			}
			if calls := f.Calls()[before:]; slices.ContainsFunc(calls, func(c string) bool {
				return strings.HasPrefix(c, "CreateVolume") || strings.HasPrefix(c, "DefineDomain")
			}) {
				t.Errorf("a refused lease made a volume or a domain: %v", calls)
			}
			if _, err := os.Stat(e.Dir.Leases()); !os.IsNotExist(err) {
				t.Errorf("a refused lease made a lease directory: %v", err)
			}
		})
	}
}

// TestStartAdmitsInSequence: the memory of an admitted lease counts for the
// next admission, though the guest has not touched it yet. With room for one
// lease under the limit, the first lease starts and the second fails with
// no_capacity; the message names what helps.
func TestStartAdmitsInSequence(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.MaxVMMemory = 1<<30 + 1<<29
	_, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	_, err = lease.Start(e, record(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.NoCapacity) {
		t.Fatalf("second Start = %v, want kind no_capacity", err)
	}
	for _, want := range []string{"VMs hold 1024 MiB", "lease needs 1024 MiB", "at most 1536 MiB", "release a lease of yours", "max_vm_memory_mib"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no_capacity message lacks %q: %v", want, err)
		}
	}
}

func TestStartRefusesARecordWithoutDomain(t *testing.T) {
	f := world(t)
	rec := record()
	rec.Domain = ""
	if _, err := lease.Start(env(t, f, &shell{up: true}), rec, lease.Options{Owner: "agent"}); !failure.Is(err, failure.Unsupported) {
		t.Errorf("Start = %v, want unsupported", err)
	}
}

// TestStartFindsTheRecordUnderTheLock: a version that werft images --prune
// deleted after Resolve gets no overlay and no domain.
func TestStartFindsTheRecordUnderTheLock(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	must(t, os.WriteFile(e.Dir.Images(), nil, 0o600))
	if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.NotFound) {
		t.Errorf("Start = %v, want not_found", err)
	}
	if calls := strings.Join(f.Calls(), "\n"); strings.Contains(calls, "CreateVolume werft werft-") || strings.Contains(calls, "DefineDomain") {
		t.Errorf("Start of a pruned version made an overlay or a domain:\n%s", calls)
	}
}

func TestStocks(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	_, err = f.DefineDomain("<domain type='kvm'><name>vm</name><memory unit='MiB'>1024</memory></domain>")
	must(t, err)
	stocks, err := lease.Stocks(f)
	if err != nil || len(stocks) != 1 || !stocks[l.Stock] {
		t.Errorf("Stocks = %v, %v, want only %s", stocks, err, l.Stock)
	}
}

func TestResolve(t *testing.T) {
	catalog := filepath.Join(t.TempDir(), "images.toml")
	must(t, os.WriteFile(catalog, []byte(`[[image]]
name = "vm-plain-20261101"
image = "vm"
tier = "plain"
[[image]]
name = "vm-plain-20261102"
image = "vm"
tier = "plain"
[[image]]
name = "vm-full-20261102"
image = "vm"
tier = "full"
[[image]]
name = "other-plain-20261103"
image = "other"
tier = "plain"
`), 0o600))
	if r, err := lease.Resolve(catalog, "vm", "plain", ""); err != nil || r.Name != "vm-plain-20261102" {
		t.Errorf("Resolve = %s, %v, want the newest version", r.Name, err)
	}
	if _, err := lease.Resolve(catalog, "other", "full", ""); !failure.Is(err, failure.NotFound) {
		t.Errorf("Resolve of a missing tier = %v, want not_found", err)
	}
	if r, err := lease.Resolve(catalog, "vm", "plain", "vm-plain-20261101"); err != nil || r.Name != "vm-plain-20261101" {
		t.Errorf("Resolve of an older stock version = %s, %v, want that version", r.Name, err)
	}
	if _, err := lease.Resolve(catalog, "vm", "plain", "vm-plain-20261030"); !failure.Is(err, failure.NotFound) {
		t.Errorf("Resolve of a missing stock version = %v, want not_found", err)
	}
	if _, err := lease.Resolve(catalog, "vm", "plain", "other-plain-20261103"); !failure.Is(err, failure.Usage) {
		t.Errorf("Resolve of a stock version of another image = %v, want usage", err)
	}
	if _, err := lease.Resolve(catalog, "vm", "full", "vm-plain-20261102"); !failure.Is(err, failure.Usage) {
		t.Errorf("Resolve of a stock version of another tier = %v, want usage", err)
	}
	if r, err := lease.Resolve(catalog, "vm", "", "vm-full-20261102"); err != nil || r.Tier != "full" {
		t.Errorf("Resolve of a stock version without a tier = %+v, %v, want the full version", r, err)
	}
	if _, err := lease.Resolve(catalog, "vm", "", "other-plain-20261103"); !failure.Is(err, failure.Usage) {
		t.Errorf("Resolve without a tier of a stock version of another image = %v, want usage", err)
	}
}

func TestRelease(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	// A domain with a lease name but no lease metadata is no lease.
	_, err = f.DefineDomain("<domain type='kvm'><name>werft-other-plain-" + l.ID + "</name></domain>")
	must(t, err)

	name, err := lease.Release(e, l.ID)
	if err != nil || name != l.Domain {
		t.Fatalf("Release = %s, %v", name, err)
	}
	if _, err := f.Domain(l.Domain); !failure.Is(err, failure.NotFound) {
		t.Errorf("%s is left: %v", l.Domain, err)
	}
	if _, err := f.Domain("werft-other-plain-" + l.ID); err != nil {
		t.Errorf("Release removed a domain without lease metadata: %v", err)
	}
	if volumes, _ := f.Volumes("werft"); slices.Contains(volumes, l.Domain+".qcow2") {
		t.Errorf("the overlay is left: %v", volumes)
	}
	if _, err := os.Stat(e.Dir.Lease(l.ID)); !os.IsNotExist(err) {
		t.Errorf("the lease directory is left: %v", err)
	}
	if name, err := lease.Release(e, l.ID); err != nil || name != "" {
		t.Errorf("second Release = %q, %v", name, err)
	}
	if _, err := lease.Release(e, "../.."); !failure.Is(err, failure.Usage) {
		t.Errorf("Release of a path = %v, want usage", err)
	}
}

// TestReleaseFinishesAHalfDoneRelease: a release that stopped after the
// overlay went finds the domain again and ends the work.
func TestReleaseFinishesAHalfDoneRelease(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	f.FailOn("UndefineDomain", failure.New(failure.Failed, "injected"))
	if _, err := lease.Release(e, l.ID); err == nil {
		t.Fatal("Release with a failing undefine succeeded")
	}
	f.FailOn("UndefineDomain", nil)
	if name, err := lease.Release(e, l.ID); err != nil || name != l.Domain {
		t.Fatalf("second Release = %s, %v", name, err)
	}
	if _, err := f.Domain(l.Domain); !failure.Is(err, failure.NotFound) {
		t.Errorf("%s is left: %v", l.Domain, err)
	}
}

// keyShell is a guest that answers SSH only once keys were typed: an
// encrypted guest takes no address before its disk is open.
type keyShell struct {
	shell
	f *virttest.Fake
}

func (s *keyShell) Run(ctx context.Context, addr guest.Addr, cmd string, in io.Reader, stdout, stderr io.Writer) error {
	s.up = slices.ContainsFunc(s.f.Calls(), func(c string) bool { return strings.HasPrefix(c, "SendKey ") })
	return s.shell.Run(ctx, addr, cmd, in, stdout, stderr)
}

func TestStartTypesTheDiskPasswordOnce(t *testing.T) {
	f := world(t)
	sh := &keyShell{f: f}
	e := env(t, f, &sh.shell)
	e.Shell = func(string) guest.Shell { return sh }
	e.H = &virttest.PromptScreen{Fake: f}
	var out bytes.Buffer
	e.Out = &out
	e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pw"}, virttest.NoTerminal{}
	l, err := lease.Start(e, luksRecord(), lease.Options{Owner: "agent"})
	must(t, err)

	// p, w, Enter: once.
	if keys := f.SentKeys(l.Domain); len(keys) != 3 || keys[2][0] != 28 {
		t.Errorf("keys = %v, want the password and Enter once", keys)
	}
	doc, err := json.Marshal(l)
	must(t, err)
	if strings.Contains(string(doc), `"pw"`) || strings.Contains(out.String(), "pw\n") {
		t.Errorf("the password shows in the JSON or the output:\n%s\n%s", doc, out.String())
	}
}

func TestStartWithoutTheDiskPassword(t *testing.T) {
	tests := map[string]image.Record{
		"pass cannot give it":     luksRecord(),
		"the record has no entry": func() image.Record { r := luksRecord(); r.DiskPasswordPass = ""; return r }(),
	}
	for name, rec := range tests {
		t.Run(name, func(t *testing.T) {
			f := world(t)
			e := env(t, f, &shell{up: true})
			e.Secrets, e.Terminal = virttest.Secrets{}, virttest.NoTerminal{}
			before := len(f.Calls())
			if _, err := lease.Start(e, rec, lease.Options{Owner: "agent"}); !failure.Is(err, failure.SecretUnavailable) {
				t.Fatalf("Start = %v, want secret_unavailable", err)
			}
			for _, c := range f.Calls()[before:] {
				t.Errorf("Start without the password called libvirt: %s", c)
			}
			if _, err := os.Stat(e.Dir.Leases()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Start without the password made %s: %v", e.Dir.Leases(), err)
			}
		})
	}
}

func TestStartReadsTheDiskPasswordFromTheKeyring(t *testing.T) {
	f := world(t)
	sh := &keyShell{f: f}
	e := env(t, f, &sh.shell)
	e.Shell = func(string) guest.Shell { return sh }
	e.H = &virttest.PromptScreen{Fake: f}
	var out bytes.Buffer
	e.Out = &out
	e.Secrets, e.Terminal = virttest.Secrets{"service=werft username=tester": "kr"}, virttest.NoTerminal{}
	rec := luksRecord()
	rec.DiskPasswordKeyring = map[string]string{"service": "werft", "username": "tester"}
	l, err := lease.Start(e, rec, lease.Options{Owner: "agent"})
	must(t, err)
	// k, r, Enter: the keyring item, not the pass entry.
	if keys := f.SentKeys(l.Domain); len(keys) != 3 || keys[0][0] != 37 {
		t.Errorf("keys = %v, want the keyring password and Enter", keys)
	}
	if !strings.Contains(out.String(), "comes from the keyring (service=werft username=tester)") {
		t.Errorf("output = %s, want the source of the password", out.String())
	}
}

func TestStartWithALockedKeyringTellsWhatToDo(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.Secrets, e.Terminal = virttest.Secrets{}, virttest.NoTerminal{}
	rec := luksRecord()
	rec.DiskPasswordKeyring, rec.DiskPasswordPass = map[string]string{"service": "werft", "username": "tester"}, ""
	_, err := lease.Start(e, rec, lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.SecretUnavailable) {
		t.Fatalf("Start = %v, want secret_unavailable", err)
	}
	for _, want := range []string{"ask the user to unlock the login keyring", "service=werft username=tester", "then run the command again", "do not print or ask for the password yourself"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to say %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "pass show") {
		t.Errorf("error = %q names pass, but the record has no pass entry", err)
	}
}

func TestStartWithALockedPasswordStoreTellsWhatToDo(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.Secrets, e.Terminal = virttest.Secrets{}, virttest.NoTerminal{}
	_, err := lease.Start(e, luksRecord(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.SecretUnavailable) {
		t.Fatalf("Start = %v, want secret_unavailable", err)
	}
	for _, want := range []string{"ask the user to unlock the password store", "pass show werft/guest-password once", "then run the command again", "do not print or ask for the password yourself"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to say %q", err, want)
		}
	}
}

func TestStartRefusesAnUntypeablePassword(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pässword"}, virttest.NoTerminal{}
	before := len(f.Calls())
	if _, err := lease.Start(e, luksRecord(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.Usage) || strings.Contains(err.Error(), "pässword") {
		t.Fatalf("Start = %v, want usage without the password", err)
	}
	for _, c := range f.Calls()[before:] {
		t.Errorf("Start with an untypeable password called libvirt: %s", c)
	}
	if _, err := os.Stat(e.Dir.Leases()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Start with an untypeable password made %s: %v", e.Dir.Leases(), err)
	}
}

// TestStartOfARefusedPasswordNamesNoRemovedDomain: the failed start removes
// the lease domain, so the error must not send the user to its console.
func TestStartOfARefusedPasswordNamesNoRemovedDomain(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{})
	e.H = &virttest.PromptScreen{Fake: f}
	e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pw"}, virttest.NoTerminal{}
	_, err := lease.Start(e, luksRecord(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "refused the typed password") {
		t.Fatalf("Start = %v, want a timeout that names the password", err)
	}
	if strings.Contains(err.Error(), "virt-viewer") {
		t.Errorf("Start names the console of the removed domain: %v", err)
	}
}

// TestStartOfARefusedKeyNamesNoDiskPassword: an sshd that refused the lease
// key ran, so the disk opened, and the error does not blame the password.
func TestStartOfARefusedKeyNamesNoDiskPassword(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{said: "tester@192.0.2.1: Permission denied (publickey).\n"})
	e.H = &virttest.PromptScreen{Fake: f}
	e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pw"}, virttest.NoTerminal{}
	_, err := lease.Start(e, luksRecord(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "Permission denied (publickey).") {
		t.Fatalf("Start = %v, want a timeout with the ssh line", err)
	}
	if strings.Contains(err.Error(), "refused the typed password") {
		t.Errorf("Start blames the disk password for a refused key: %v", err)
	}
}

// TestStartOfAnotherSSHErrorKeepsTheDiskPassword: an ssh error that is no
// refused key leaves the disk password as a cause, so the error names both.
func TestStartOfAnotherSSHErrorKeepsTheDiskPassword(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{said: "ssh: connect to host 192.0.2.1 port 22: Connection timed out\n"})
	e.H = &virttest.PromptScreen{Fake: f}
	e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pw"}, virttest.NoTerminal{}
	_, err := lease.Start(e, luksRecord(), lease.Options{Owner: "agent"})
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "refused the typed password") ||
		!strings.Contains(err.Error(), "the last ssh try said: ssh: connect to host 192.0.2.1 port 22: Connection timed out") {
		t.Errorf("Start = %v, want the disk password hint and the ssh line", err)
	}
}

// TestStartOfAPlainImageTypesNothing: an image without the LUKS marker
// reads no secret.
func TestStartOfAPlainImageTypesNothing(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	if keys := f.SentKeys(l.Domain); len(keys) != 0 {
		t.Errorf("keys = %v, want none", keys)
	}
}

// TestStartGivesAnSSHCommandAShellKeepsWhole: the shell of an agent splits
// a state directory with a space, and reads a quote.
func TestStartGivesAnSSHCommandAShellKeepsWhole(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.Dir = state.Dir(filepath.Join(t.TempDir(), "My 'State'"))
	must(t, os.MkdirAll(string(e.Dir), 0o700))
	must(t, os.WriteFile(e.Dir.Images(), []byte(catalogTOML), 0o600))
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent"})
	must(t, err)
	args := strings.TrimPrefix(l.SSH, "ssh ")
	out, err := exec.Command("sh", "-c", `printf '%s\n' `+args).Output()
	must(t, err)
	if got, want := string(out), "-F\n"+l.SSHConfig+"\n"+l.ID+"\n"; got != want {
		t.Errorf("the shell reads %q as %q, want %q", l.SSH, got, want)
	}
}

func TestStartRefusesALifetimeOutOfBounds(t *testing.T) {
	for _, o := range []lease.Options{
		{Lifetime: time.Second}, {Lifetime: lease.MinLifetime - 1}, {Lifetime: lease.MaxLifetime + 1},
		{Lifetime: lease.MinDesktopLifetime - 1, Desktop: true},
	} {
		f := world(t)
		before := len(f.Calls())
		if _, err := lease.Start(env(t, f, &shell{up: true}), record(), o); !failure.Is(err, failure.Usage) {
			t.Errorf("Start for %v, desktop %v = %v, want usage", o.Lifetime, o.Desktop, err)
		}
		if calls := f.Calls()[before:]; len(calls) > 0 {
			t.Errorf("a refused lifetime called libvirt: %q", calls)
		}
	}
}

func TestStartRefusesASizeTheImageCannotTake(t *testing.T) {
	f := world(t)
	rec := record()
	rec.Domain = strings.Replace(rec.Domain, "<memory ", "<maxMemory slots='4' unit='MiB'>4096</maxMemory><memory ", 1)
	before := len(f.Calls())
	if _, err := lease.Start(env(t, f, &shell{up: true}), rec, lease.Options{Memory: 2 << 30}); !failure.Is(err, failure.Unsupported) || !strings.Contains(err.Error(), "maxMemory") {
		t.Errorf("Start = %v, want unsupported for the maxMemory", err)
	}
	if calls := f.Calls()[before:]; len(calls) > 0 {
		t.Errorf("a refused size called libvirt: %q", calls)
	}
}

// TestStartReportsWhyTheAddressIsUnknown: a lost connection is no missing
// vsock device.
func TestStartReportsWhyTheAddressIsUnknown(t *testing.T) {
	f := world(t)
	f.FailOn("DomainXML", failure.New(failure.Failed, "lost the connection to libvirt"))
	_, err := lease.Start(env(t, f, &shell{up: true}), record(), lease.Options{Owner: "agent"})
	if err == nil || !strings.Contains(err.Error(), "lost the connection to libvirt") || strings.Contains(err.Error(), "vsock CID") {
		t.Errorf("Start = %v, want the libvirt error", err)
	}
}

// TestStartTypesNothingAtAnOpenDisk: a person opened the disk in the viewer
// window, and the login screen holds still as a prompt does. sshd of the guest
// shows it, also when it refuses the key.
func TestStartTypesNothingAtAnOpenDisk(t *testing.T) {
	for name, tt := range map[string]struct {
		sh      *shell
		systemd int
	}{
		"login":             {&shell{up: true}, guest.VsockSystemd},
		"login over DHCP":   {&shell{up: true}, guest.TCPSystemd},
		"refused lease key": {&shell{said: "tester@vsock/3: Permission denied (publickey).\n"}, guest.VsockSystemd},
	} {
		t.Run(name, func(t *testing.T) {
			f := world(t)
			e := env(t, f, tt.sh)
			var out bytes.Buffer
			var keys [][]uint32
			e.H, e.Out = &openDisk{PromptScreen: &virttest.PromptScreen{Fake: f}, keys: &keys}, &out
			e.View = func(string) {}
			e.Secrets, e.Terminal = virttest.Secrets{"werft/guest-password": "pw"}, virttest.NoTerminal{}
			var probed []string
			e.Shell = func(config string) guest.Shell {
				return probeShell{tt.sh, func() {
					if strings.HasSuffix(config, ".probe") {
						if _, err := os.Stat(strings.TrimSuffix(config, ".probe")); !errors.Is(err, os.ErrNotExist) {
							t.Errorf("the lease has its ssh_config while it still boots: %v", err)
						}
						probed = append(probed, config)
					}
				}}
			}
			rec := luksRecord()
			rec.Systemd = tt.systemd
			l, err := lease.Start(e, rec, lease.Options{Owner: "agent"})
			if (err == nil) != tt.sh.up {
				t.Fatalf("Start = %v", err)
			}
			// A failed start sends a wake key for its last screen, and no p.
			if slices.ContainsFunc(keys, func(k []uint32) bool { return slices.Contains(k, 25) }) {
				t.Errorf("werft typed at an open disk: %v", keys)
			}
			if len(probed) == 0 {
				t.Error("nothing asked whether the disk is open")
			}
			if !strings.Contains(out.String(), "Type nothing in the viewer window") {
				t.Errorf("no word on the viewer window:\n%s", out.String())
			}
			if err == nil {
				if _, err := os.Stat(l.SSHConfig + ".probe"); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the ssh_config of the probe is left: %v", err)
				}
			}
		})
	}
}

// probeShell calls before ahead of each login.
type probeShell struct {
	*shell
	before func()
}

func (s probeShell) Run(ctx context.Context, addr guest.Addr, cmd string, in io.Reader, stdout, stderr io.Writer) error {
	s.before()
	return s.shell.Run(ctx, addr, cmd, in, stdout, stderr)
}

// openDisk gives each NIC a DHCP lease, as a guest that booted takes one, and
// keeps the keys sent to any domain.
type openDisk struct {
	*virttest.PromptScreen
	keys *[][]uint32
}

func (*openDisk) DHCPLeases(_, mac string) ([]virt.DHCPLease, error) {
	return []virt.DHCPLease{{MAC: mac, IP: "192.168.122.50"}}, nil
}

func (h *openDisk) SendKey(domain string, keycodes []uint32, hold time.Duration) error {
	*h.keys = append(*h.keys, keycodes)
	return h.PromptScreen.SendKey(domain, keycodes, hold)
}
