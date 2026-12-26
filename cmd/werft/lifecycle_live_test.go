//go:build live

package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/domxml"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/livetest"
	"github.com/hk9890/werft/internal/virt"
)

// TestLifecycleLive drives werft list, start and stop against a scratch
// domain on qemu:///system. list also reads every other domain on the host,
// and changes none.
func TestLifecycleLive(t *testing.T) {
	h := livetest.Connect(t)
	g := livetest.NewGuest(t, h, "werft-test-lc-life")

	livetest.Must(t, h.CreateSnapshot(g.Name, "native", ""), "create reset point")
	livetest.Must(t, h.SetDomainDescription(g.Name, domxml.LUKSMarker), "set LUKS marker")

	e := listEntry(t, g.Name)
	if e["state"] != "shut off" || e["reset_point_count"] != float64(1) || e["luks"] != true ||
		e["size_bytes"] != float64(10<<30) || e["used_bytes"] == nil || e["address"] != "" {
		t.Errorf("list entry of the shut-off domain = %v", e)
	}
	livetest.Must(t, h.SetDomainDescription(g.Name, ""), "remove LUKS marker")

	doc := werftJSON(t, 0, "start", g.Name)
	addr, _ := doc["address"].(string)
	cid, err := strconv.ParseUint(strings.TrimPrefix(addr, "vsock/"), 10, 32)
	if doc["already_running"] != false || !strings.HasPrefix(addr, "vsock/") || err != nil {
		t.Fatalf("start = %v", doc)
	}
	g.CID = uint32(cid)
	waitSSH(t, g)
	if e := listEntry(t, g.Name); e["state"] != "running" || e["address"] != addr {
		t.Errorf("list entry of the running domain = %v, want address %s", e, addr)
	}
	if doc := werftJSON(t, 0, "start", g.Name); doc["already_running"] != true {
		t.Errorf("second start = %v", doc)
	}

	if doc := werftJSON(t, 0, "stop", g.Name); doc["result"] != "shut_down" {
		t.Errorf("stop = %v", doc)
	}
	if s, err := h.DomainState(g.Name); err != nil || s != virt.StateShutOff {
		t.Fatalf("state after stop = %v, %v", s, err)
	}
	if doc := werftJSON(t, 0, "stop", g.Name); doc["result"] != "already_shut_off" {
		t.Errorf("stop of a shut-off domain = %v", doc)
	}

	werftJSON(t, 0, "start", g.Name)
	if doc := werftJSON(t, 0, "stop", "--force", g.Name); doc["result"] != "forced_off" {
		t.Errorf("stop --force = %v", doc)
	}
	if doc := werftJSON(t, 3, "stop", "werft-test-lc-none"); doc["error"] == nil {
		t.Errorf("stop of an unknown domain = %v", doc)
	}
}

// TestStopOfATransientDomainLive: libvirt forgets a transient domain once it
// shut down, and werft stop counts that as shut down. Control: the domain
// still runs after the undefine made it transient.
func TestStopOfATransientDomainLive(t *testing.T) {
	h := livetest.Connect(t)
	g := livetest.NewGuest(t, h, "werft-test-lc-transient")
	g.Boot()
	livetest.Must(t, h.UndefineDomain(g.Name, virt.UndefineKeepNVRAM), "undefine the running domain")
	if s, err := h.DomainState(g.Name); err != nil || s != virt.StateRunning {
		t.Fatalf("control: state after the undefine = %v, %v, want running", s, err)
	}
	if doc := werftJSON(t, 0, "stop", g.Name); doc["result"] != "shut_down" {
		t.Errorf("stop = %v", doc)
	}
	if _, err := h.Domain(g.Name); !failure.Is(err, failure.NotFound) {
		t.Errorf("the transient domain is left: %v", err)
	}
}
