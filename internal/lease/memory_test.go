package lease_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/virttest"
)

const meminfoText = "MemTotal:       33554432 kB\nMemFree:         1048576 kB\nMemAvailable:    8388608 kB\nSwapTotal:       2097152 kB\nSwapFree:        1048576 kB\n"

func meminfoFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meminfo")
	must(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func startDomain(t *testing.T, f *virttest.Fake, name, mem string) {
	t.Helper()
	_, err := f.DefineDomain(domainOf(name, mem, false))
	must(t, err)
	must(t, f.StartDomain(name))
}

// TestReadMemoryUse: a running VM and a lease in any state count, each with
// its configured memory, and only the lease names its id and owner. A lease
// of another state directory counts and is named too. Control: a shut-off VM
// that is no lease is not listed. The read changes nothing.
func TestReadMemoryUse(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.MaxVMMemory = 8 << 30
	l, err := lease.Start(e, record(), lease.Options{Owner: "agent", Session: "s-1"})
	must(t, err)
	startDomain(t, f, "build", "2048")
	_, err = f.DefineDomain(domainOf("off", "4096", false))
	must(t, err)
	foreign := strings.Replace(domainOf("werft-vm-plain-other1", "512", true), "</werft:owner>", "</werft:owner><werft:state>/elsewhere</werft:state>", 1)
	_, err = f.DefineDomain(foreign)
	must(t, err)
	before := len(f.Calls())

	m, err := lease.ReadMemoryUse(e, meminfoFile(t, meminfoText))
	must(t, err)
	if want := (lease.HostMemory{TotalMiB: 32768, AvailableMiB: 8192, SwapTotalMiB: 2048, SwapFreeMiB: 1024}); m.Host != want {
		t.Errorf("host = %+v, want %+v", m.Host, want)
	}
	if m.LimitMiB != 8192 || m.UsedMiB != 3584 || m.FreeMiB != 4608 {
		t.Errorf("limit, used, free = %d, %d, %d; want 8192, 3584, 4608", m.LimitMiB, m.UsedMiB, m.FreeMiB)
	}
	want := []lease.VMMemory{
		{Domain: "build", State: "running", MemoryMiB: 2048},
		{Domain: l.Domain, State: "running", MemoryMiB: 1024, ID: l.ID, Owner: "agent", Session: "s-1", Created: l.Created, Expiry: l.Expiry},
		{Domain: "werft-vm-plain-other1", State: "shut off", MemoryMiB: 512, ID: "other1", Owner: "other"},
	}
	byDomain := func(a, b lease.VMMemory) int { return strings.Compare(a.Domain, b.Domain) }
	slices.SortFunc(want, byDomain)
	if got := slices.SortedFunc(slices.Values(m.VMs), byDomain); !slices.Equal(got, want) {
		t.Errorf("VMs = %+v\nwant  %+v", got, want)
	}
	for _, call := range f.Calls()[before:] {
		for _, change := range []string{"Define", "Undefine", "Destroy", "Start", "Set", "Create", "Delete"} {
			if strings.HasPrefix(call, change) {
				t.Errorf("the read made the change %q", call)
			}
		}
	}
}

// TestReadMemoryUseAgreesWithAdmission: a lease of exactly the free memory
// starts, and then none is free. A VM that was started over the limit leaves
// 0 free, not a negative size.
func TestReadMemoryUseAgreesWithAdmission(t *testing.T) {
	f := world(t)
	e := env(t, f, &shell{up: true})
	e.MaxVMMemory = 3 << 30
	startDomain(t, f, "build", "1024")
	read := func() lease.MemoryUse {
		t.Helper()
		m, err := lease.ReadMemoryUse(e, meminfoFile(t, meminfoText))
		must(t, err)
		return m
	}
	free := read().FreeMiB << 20
	if _, err := lease.Start(e, record(), lease.Options{Owner: "agent", Memory: free + 1<<20}); !failure.Is(err, failure.NoCapacity) {
		t.Errorf("a lease of 1 MiB more than the free memory = %v, want no_capacity", err)
	}
	_, err := lease.Start(e, record(), lease.Options{Owner: "agent", Memory: free})
	must(t, err)
	if m := read(); m.FreeMiB != 0 || m.UsedMiB != 3072 {
		t.Errorf("after the lease: free %d, used %d; want 0 and 3072", m.FreeMiB, m.UsedMiB)
	}
	startDomain(t, f, "second", "1024")
	if m := read(); m.FreeMiB != 0 || m.UsedMiB != 4096 {
		t.Errorf("over the limit: free %d, used %d; want 0 and 4096", m.FreeMiB, m.UsedMiB)
	}
}

func TestReadMemoryUseFails(t *testing.T) {
	for name, path := range map[string]string{
		"no file":         filepath.Join(t.TempDir(), "none"),
		"no MemAvailable": meminfoFile(t, strings.Replace(meminfoText, "MemAvailable", "Other", 1)),
		"no number":       meminfoFile(t, strings.Replace(meminfoText, "2097152 kB", "many", 1)),
	} {
		if m, err := lease.ReadMemoryUse(env(t, world(t), &shell{}), path); !failure.Is(err, failure.Failed) {
			t.Errorf("%s: ReadMemoryUse = %+v, %v; want kind failed", name, m, err)
		}
	}
}

// TestCancelledLeaseReportsNoMemoryPressure: nobody waits for a lease whose
// caller cancelled it, so its refusal starts no program. Control: the same
// refusal without the cancel starts it.
func TestCancelledLeaseReportsNoMemoryPressure(t *testing.T) {
	f := world(t)
	startDomain(t, f, "build", "1024")
	e := env(t, f, &shell{up: true})
	e.MaxVMMemory = 1 << 30
	e.Meminfo = meminfoFile(t, meminfoText)
	starts := 0
	e.OnMemoryPressure = func(_, _ *os.File) error { starts++; return nil }
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tt := range []struct {
		ctx  context.Context
		want int
	}{{cancelled, 0}, {context.Background(), 1}} {
		e.Ctx = tt.ctx
		if _, err := lease.Start(e, record(), lease.Options{Owner: "agent"}); !failure.Is(err, failure.NoCapacity) || starts != tt.want {
			t.Errorf("Start = %v with %d starts, want no_capacity with %d", err, starts, tt.want)
		}
	}
}
