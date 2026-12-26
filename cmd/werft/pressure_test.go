package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/state"
)

// pressureHost is a stockHost with a limit of 3 GiB, a running 2 GiB VM
// "build", and on_memory_pressure = "ask" in config.toml: a lease of the
// 2 GiB stock image does not fit.
func pressureHost(t *testing.T) *lifecycleHost {
	t.Helper()
	lh := stockHost(t, 3072)
	fakeMeminfo(t)
	config := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "werft", "config.toml")
	if err := os.WriteFile(config, []byte("max_vm_memory_mib = 3072\non_memory_pressure = \"ask\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lh.fake.DefineDomain("<domain type='kvm'><name>build</name><memory unit='GiB'>2</memory></domain>"); err != nil {
		t.Fatal(err)
	}
	if err := lh.fake.StartDomain("build"); err != nil {
		t.Fatal(err)
	}
	return lh
}

func pressureStamp(t *testing.T) string {
	t.Helper()
	dir, err := state.Root()
	if err != nil {
		t.Fatal(err)
	}
	return dir.MemoryPressure()
}

// TestMemoryPressure: a lease refused for memory starts the program of
// on_memory_pressure with the refused request and the memory document. The
// request has the tier and the size that the lease would get, also when no
// flag names them.
func TestMemoryPressure(t *testing.T) {
	lh := pressureHost(t)
	noCapacity(t, lh, []string{"lease", "ubuntu-26-04", "--stock", "ubuntu-26-04-plain-20261102", "--owner", "agent-b", "--session", "s-2"})
	if len(lh.started) != 1 {
		t.Fatalf("started %+v, want one program", lh.started)
	}
	if want := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "werft", "ask"); lh.started[0].path != want {
		t.Errorf("program = %q, want %q", lh.started[0].path, want)
	}
	var doc struct {
		Request map[string]any
		Memory  struct {
			Free int `json:"free_mib"`
			VMs  []map[string]any
		}
	}
	if err := json.Unmarshal([]byte(lh.started[0].stdin), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"image": "ubuntu-26-04", "tier": "plain", "memory_mib": 2048.0, "owner": "agent-b", "session": "s-2"}
	if fmt.Sprint(doc.Request) != fmt.Sprint(want) {
		t.Errorf("request = %v, want %v", doc.Request, want)
	}
	if doc.Memory.Free != 1024 || len(doc.Memory.VMs) != 1 || doc.Memory.VMs[0]["domain"] != "build" {
		t.Errorf("memory = %+v, want 1024 MiB free and the VM build", doc.Memory)
	}
}

// TestMemoryPressureInterval: refusals within 10 minutes of a start do not
// start the program again. A time in the future does not count.
func TestMemoryPressureInterval(t *testing.T) {
	for _, tt := range []struct {
		name string
		age  time.Duration
		want int
	}{
		{"just started", 0, 1},
		{"9 minutes ago", 9 * time.Minute, 1},
		{"10 minutes ago", 10 * time.Minute, 2},
		{"in the future", -time.Hour, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lh := pressureHost(t)
			noCapacity(t, lh, []string{"lease", "ubuntu-26-04"})
			at := time.Now().Add(-tt.age)
			if err := os.Chtimes(pressureStamp(t), at, at); err != nil {
				t.Fatal(err)
			}
			noCapacity(t, lh, []string{"lease", "ubuntu-26-04"})
			if len(lh.started) != tt.want {
				t.Errorf("the program started %d times, want %d", len(lh.started), tt.want)
			}
		})
	}
}

// TestMemoryPressureFails: a program that does not start, or a memory
// document that werft cannot make, gives a warning, and the lease still fails
// with no_capacity. The next refusal tries again.
func TestMemoryPressureFails(t *testing.T) {
	lh := pressureHost(t)
	lh.startErr = errors.New("permission denied")
	for range 2 {
		if r := noCapacity(t, lh, []string{"lease", "ubuntu-26-04"}); !strings.Contains(r.stderr, "warning: on_memory_pressure did not start: permission denied") {
			t.Errorf("stderr = %q, want the warning", r.stderr)
		}
	}
	lh.startErr = nil
	readable := meminfo
	meminfo = filepath.Join(t.TempDir(), "none")
	if r := noCapacity(t, lh, []string{"lease", "ubuntu-26-04"}); !strings.Contains(r.stderr, "read the host memory") || len(lh.started) != 0 {
		t.Errorf("stderr = %q, started %+v; want a warning and no start", r.stderr, lh.started)
	}
	meminfo = readable
	if noCapacity(t, lh, []string{"lease", "ubuntu-26-04"}); len(lh.started) != 1 {
		t.Errorf("after the repair, started %+v, want one program", lh.started)
	}
}

// TestMemoryPressureNeedsALeaseThatCanFit: no release makes room for a lease
// larger than the limit, so its refusal starts nothing.
func TestMemoryPressureNeedsALeaseThatCanFit(t *testing.T) {
	lh := pressureHost(t)
	noCapacity(t, lh, []string{"lease", "ubuntu-26-04", "--memory", "3073"})
	if _, err := os.Stat(pressureStamp(t)); len(lh.started) != 0 || !os.IsNotExist(err) {
		t.Errorf("started %+v, stamp %v; want neither", lh.started, err)
	}
}
