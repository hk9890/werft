//go:build live

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/livetest"
	"github.com/hk9890/werft/internal/state"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	config := filepath.Join(t.TempDir(), "werft", "config.toml")
	livetest.Must(t, os.MkdirAll(filepath.Dir(config), 0o700), "create config directory")
	livetest.Must(t, os.WriteFile(config, []byte(fmt.Sprintf("pool = %q\n", livetest.Pool)), 0o600), "write config")
	t.Setenv("XDG_CONFIG_HOME", filepath.Dir(filepath.Dir(config)))
}

// liveCLI is one invocation with the real adapters. A viewer that opens
// fails the test.
func liveCLI(t *testing.T, stdout, stderr io.Writer) *cli {
	return &cli{
		stdout: stdout, stderr: stderr, dial: dialLibvirt, shell: openSSH, host: hostSystem, sleep: time.Sleep,
		openViewer: func(domain string) error { t.Errorf("a viewer opened on %s", domain); return nil },
	}
}

// runJSON runs werft --json with args, which must exit with code, parses its
// document into doc, and returns its stderr.
func runJSON(t *testing.T, code int, doc any, args ...string) (stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	if got := liveCLI(t, &out, &errOut).run(append([]string{"--json"}, args...)); got != code {
		t.Fatalf("werft %q exited %d, want %d\nstdout: %s\nstderr: %s", args, got, code, out.String(), errOut.String())
	}
	livetest.Must(t, json.Unmarshal(out.Bytes(), doc), "parse the output of werft "+strings.Join(args, " "))
	return errOut.String()
}

func werftJSON(t *testing.T, code int, args ...string) map[string]any {
	t.Helper()
	var doc map[string]any
	runJSON(t, code, &doc, args...)
	return doc
}

// werftList is werftJSON for a command that prints an array.
func werftList(t *testing.T, args ...string) []map[string]any {
	t.Helper()
	var list []map[string]any
	runJSON(t, 0, &list, args...)
	return list
}

// listEntry is the entry of the VM name in werft list.
func listEntry(t *testing.T, name string) map[string]any {
	t.Helper()
	entries := werftList(t, "list")
	i := slices.IndexFunc(entries, func(e map[string]any) bool { return e["name"] == name })
	if i < 0 {
		t.Fatalf("werft list has no %s: %v", name, entries)
	}
	return entries[i]
}

// leaseIDs is the IDs werft leases lists.
func leaseIDs(t *testing.T) []string {
	t.Helper()
	ids := []string{}
	for _, l := range werftList(t, "leases") {
		ids = append(ids, l["id"].(string))
	}
	return ids
}

// waitSSH waits until the guest answers, so it has booted far enough to
// react to an ACPI shutdown.
func waitSSH(t *testing.T, g *livetest.Guest) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		if _, err := g.SSH("true"); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no SSH over vsock/%d\nconsole:\n%s", g.CID, livetest.ConsoleTail(g.H, g.ConsoleVolume()))
		}
		time.Sleep(5 * time.Second)
	}
}

// leaseSSH runs the ssh command werft lease printed, with cmd.
func leaseSSH(t *testing.T, ssh, cmd string) string {
	t.Helper()
	args := append(strings.Fields(ssh)[1:], "--", cmd)
	out, err := exec.Command("ssh", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s -- %q: %v\n%s", ssh, cmd, err, out)
	}
	return strings.TrimSpace(string(out))
}

// leaseAttempt runs cmd with a time limit: a connection that the reboot cut
// gets no reset from the guest, and ssh would wait on it for minutes.
func leaseAttempt(ssh, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ssh", append(strings.Fields(ssh)[1:], "--", cmd)...).Output()
	return strings.TrimSpace(string(out)), err
}

// werftPublicKey is the public half of the werft key in dir.
func werftPublicKey(t *testing.T, dir state.Dir) string {
	t.Helper()
	key, err := guest.PublicKey(dir.SSHKey())
	livetest.Must(t, err, "read the werft key")
	return key
}
