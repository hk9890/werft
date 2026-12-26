package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/lease"
)

// fakeMeminfo is a host with 8 GiB of memory, 3 GiB of it available.
func fakeMeminfo(t *testing.T) {
	t.Helper()
	saved := meminfo
	t.Cleanup(func() { meminfo = saved })
	meminfo = filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal: 8388608 kB\nMemAvailable: 3145728 kB\nSwapTotal: 1048576 kB\nSwapFree: 0 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestMemory: werft memory gives the limit of config.toml and each VM that
// counts for it. An expired lease is listed and stays: the command reaps
// nothing.
func TestMemory(t *testing.T) {
	lh := stockHost(t, 6144)
	fakeMeminfo(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	const expired = "werft-vm-plain-old111"
	for name, meta := range map[string]string{
		"build": "",
		expired: "<metadata><werft:lease xmlns:werft='" + lease.Namespace + "'><werft:owner>agent</werft:owner><werft:session>s-1</werft:session><werft:created>2026-11-03T05:00:00Z</werft:created><werft:expiry>2026-11-03T09:00:00Z</werft:expiry></werft:lease></metadata>",
	} {
		if _, err := lh.fake.DefineDomain("<domain type='kvm'><name>" + name + "</name><memory unit='GiB'>2</memory>" + meta + "</domain>"); err != nil {
			t.Fatal(err)
		}
		if err := lh.fake.StartDomain(name); err != nil {
			t.Fatal(err)
		}
	}

	r := lh.run("--json", "memory")
	var m struct {
		Host  map[string]int `json:"host"`
		Limit int            `json:"limit_mib"`
		Used  int            `json:"used_mib"`
		Free  int            `json:"free_mib"`
		VMs   []map[string]any
	}
	if err := json.Unmarshal([]byte(r.stdout), &m); r.code != 0 || err != nil {
		t.Fatalf("memory = %+v, %v", r, err)
	}
	if m.Limit != 6144 || m.Used != 4096 || m.Free != 2048 || m.Host["total_mib"] != 8192 || m.Host["available_mib"] != 3072 ||
		m.Host["swap_total_mib"] != 1024 || m.Host["swap_free_mib"] != 0 || len(m.VMs) != 2 {
		t.Errorf("memory = %+v", m)
	}
	for _, vm := range m.VMs {
		_, hasID := vm["id"]
		_, hasExpiry := vm["expiry"]
		isLease := vm["domain"] == expired
		if hasID != isLease || hasExpiry != isLease || (vm["session"] == "s-1") != isLease || vm["memory_mib"] != 2048.0 {
			t.Errorf("VM = %v, want 2048 MiB, and an id and an expiry only for the lease", vm)
		}
	}
	if _, err := lh.fake.Domain(expired); err != nil {
		t.Errorf("werft memory released the expired lease: %v", err)
	}

	r = lh.run("memory")
	for _, want := range []string{"4096 MiB of at most 6144 MiB, 2048 MiB free for new leases", "3072 MiB available", "OWNER", "old111", "SESSION", "s-1"} {
		if r.code != 0 || !strings.Contains(r.stdout, want) {
			t.Errorf("memory text = %+v, want %q", r, want)
		}
	}
	if r := lh.run("memory", "x"); r.code != exitCodes[failure.Usage] {
		t.Errorf("memory x = %+v, want exit 2", r)
	}
}
