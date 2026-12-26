package lease

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
)

// pressureInterval is the least time between two starts of OnMemoryPressure:
// refused agents try again, and each start can disturb every other agent.
const pressureInterval = 10 * time.Minute

// memoryPressure is the document OnMemoryPressure gets on stdin.
type memoryPressure struct {
	Request refusedLease `json:"request"`
	Memory  MemoryUse    `json:"memory"`
}

type refusedLease struct {
	Image     string `json:"image"`
	Tier      string `json:"tier"`
	MemoryMiB uint64 `json:"memory_mib"`
	Owner     string `json:"owner"`
	Session   string `json:"session"`
}

// MemoryUse is who uses the memory of the host, and what a new lease can
// take. Sizes are in MiB, as werft lease --memory takes them.
type MemoryUse struct {
	Host HostMemory `json:"host"`
	// LimitMiB is the memory all VMs together can have when a lease starts,
	// UsedMiB what the VMs have, and FreeMiB the rest. werft lease admits by
	// the same numbers, but reaps the expired leases first, so it can find
	// more free.
	LimitMiB uint64     `json:"limit_mib"`
	UsedMiB  uint64     `json:"used_mib"`
	FreeMiB  uint64     `json:"free_mib"`
	VMs      []VMMemory `json:"vms"`
}

// HostMemory is the memory of the host as the kernel sees it.
type HostMemory struct {
	TotalMiB uint64 `json:"total_mib"`
	// AvailableMiB is what programs can still take without swapping; the
	// page cache counts as available.
	AvailableMiB uint64 `json:"available_mib"`
	SwapTotalMiB uint64 `json:"swap_total_mib"`
	SwapFreeMiB  uint64 `json:"swap_free_mib"`
}

// VMMemory is a VM that counts for the limit. The fields after MemoryMiB are
// those of its lease, and absent for a VM that is no lease.
type VMMemory struct {
	Domain    string    `json:"domain"`
	State     string    `json:"state"`
	MemoryMiB uint64    `json:"memory_mib"`
	ID        string    `json:"id,omitempty"`
	Owner     string    `json:"owner,omitempty"`
	Session   string    `json:"session,omitempty"`
	Created   time.Time `json:"created,omitzero"`
	Expiry    time.Time `json:"expiry,omitzero"`
}

// ReadMemoryUse reads the VMs from libvirt and the host memory from the file
// meminfo, /proc/meminfo. It changes nothing: an expired lease counts, as its
// VM still has its memory. It names the leases of every state directory,
// because all of them count for the limit.
func ReadMemoryUse(e Env, meminfo string) (MemoryUse, error) {
	host, err := readHostMemory(meminfo)
	if err != nil {
		return MemoryUse{}, err
	}
	limit, err := vmLimit(e)
	if err != nil {
		return MemoryUse{}, err
	}
	all, err := holders(e.H)
	if err != nil {
		return MemoryUse{}, err
	}
	leases, err := scan(e)
	if err != nil {
		return MemoryUse{}, err
	}
	used := committed(all)
	m := MemoryUse{Host: host, LimitMiB: limit >> 20, UsedMiB: used >> 20, FreeMiB: (limit - min(used, limit)) >> 20, VMs: []VMMemory{}}
	for _, h := range all {
		vm := VMMemory{Domain: h.domain, State: h.state.String(), MemoryMiB: h.memory >> 20}
		for _, l := range leases {
			if l.Domain == h.domain {
				vm.ID, vm.Owner, vm.Session, vm.Created, vm.Expiry = l.ID, l.Owner, l.Session, l.Created, l.Expiry
			}
		}
		m.VMs = append(m.VMs, vm)
	}
	return m, nil
}

// reportMemoryPressure starts e.OnMemoryPressure, unless it started less than
// pressureInterval ago. The document file is its stdin, and the time of the
// file is the time of the last start: a start that fails removes it. A time in
// the future, from a clock that was wrong, does not count. The caller holds
// the global lock, so two refusals start the program once.
func reportMemoryPressure(e Env, refused refusedLease) error {
	path := e.Dir.MemoryPressure()
	if last, err := os.Stat(path); err == nil {
		if age := e.Now().Sub(last.ModTime()); age >= 0 && age < pressureInterval {
			return nil
		}
	}
	use, err := ReadMemoryUse(e, e.Meminfo)
	if err != nil {
		return err
	}
	doc, err := json.Marshal(memoryPressure{Request: refused, Memory: use})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.Dir.Logs(), 0o700); err != nil {
		return err
	}
	// O_APPEND: an earlier start can still write to the same log.
	log, err := os.OpenFile(filepath.Join(e.Dir.Logs(), "memory-pressure.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	if err := state.WriteAtomic(path, doc); err != nil {
		return err
	}
	stdin, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = stdin.Close() }()
	if err := e.OnMemoryPressure(stdin, log); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func readHostMemory(path string) (HostMemory, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return HostMemory{}, failure.Wrap(failure.Failed, err, "read the host memory")
	}
	var m HostMemory
	for name, field := range map[string]*uint64{
		"MemTotal": &m.TotalMiB, "MemAvailable": &m.AvailableMiB, "SwapTotal": &m.SwapTotalMiB, "SwapFree": &m.SwapFreeMiB,
	} {
		_, rest, ok := strings.Cut("\n"+string(data), "\n"+name+":")
		var kib uint64
		if _, err := fmt.Sscanf(rest, "%d kB", &kib); !ok || err != nil {
			return HostMemory{}, failure.New(failure.Failed, "%s gives no %s in kB", path, name)
		}
		*field = kib >> 10
	}
	return m, nil
}

// vmLimit is the memory all VMs together can have when a lease starts. It is
// never more than the host has.
func vmLimit(e Env) (uint64, error) {
	total, err := e.H.HostTotalMemory()
	if err != nil {
		return 0, err
	}
	if e.MaxVMMemory == 0 {
		return total - min(HostReserve, total), nil
	}
	return min(e.MaxVMMemory, total), nil
}

// holder is a domain that counts for the limit, with its configured memory
// in bytes.
type holder struct {
	domain string
	state  virt.State
	memory uint64
}

// holders is every domain that is not shut off, and every lease domain in any
// state: a lease that is defined but not started yet takes its memory when it
// starts. A domain counts with its configured memory and not with what it
// takes from the host now: a guest that has not touched its memory yet can
// still do so. A domain that goes during the count holds nothing.
func holders(h virt.Hypervisor) ([]holder, error) {
	domains, err := h.Domains()
	if err != nil {
		return nil, err
	}
	var all []holder
	for _, d := range domains {
		s, err := h.DomainState(d.Name)
		if failure.Is(err, failure.NotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if s == virt.StateShutOff {
			_, err := h.DomainMetadata(d.Name, Namespace)
			if failure.Is(err, failure.NotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		text, err := h.DomainXML(d.Name, true)
		if failure.Is(err, failure.NotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		dom, err := domxml.Parse(text)
		if err != nil {
			return nil, failure.Wrap(failure.Failed, err, "the definition of %s", d.Name)
		}
		n, err := domxml.Memory(dom)
		if err != nil {
			return nil, failure.Wrap(failure.Failed, err, "the memory of %s", d.Name)
		}
		all = append(all, holder{domain: d.Name, state: s, memory: n})
	}
	return all, nil
}

func committed(all []holder) uint64 {
	var sum uint64
	for _, h := range all {
		sum += h.memory
	}
	return sum
}
