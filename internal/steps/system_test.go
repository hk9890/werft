package steps_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/steps"
)

// hostTool puts a stub of a host tool on PATH alone.
func hostTool(t *testing.T, name, body string) {
	t.Helper()
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestCopySSHKeyOffersNoKeyAndNoUserConfig(t *testing.T) {
	hostTool(t, "ssh-copy-id", `printf '%s\n' "$@"`)
	proxy := "ProxyCommand=" + guest.SSHProxy + " %h %p"
	for host, viaProxy := range map[string]bool{"vsock/3": true, "192.0.2.1": false} {
		var out bytes.Buffer
		must(t, steps.System{Out: &out}.CopySSHKey(guest.Addr{User: "tester", Host: host}, "/state/id_ed25519.pub"))
		args := strings.Split(strings.TrimSpace(out.String()), "\n")
		got := strings.Join(args, " ")
		for _, want := range []string{"-f -i /state/id_ed25519.pub", "-F /dev/null", "-o PubkeyAuthentication=no"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: ssh-copy-id %s, want %s", host, got, want)
			}
		}
		if strings.Contains(got, proxy) != viaProxy || args[len(args)-1] != "tester@"+host {
			t.Errorf("%s: ssh-copy-id %s, want the vsock proxy %v and the login last", host, got, viaProxy)
		}
	}
	hostTool(t, "ssh-copy-id", "exit 1")
	if err := (steps.System{Out: &bytes.Buffer{}}).CopySSHKey(guest.Addr{User: "tester", Host: "vsock/3"}, "k"); err == nil {
		t.Error("a failed ssh-copy-id gave no error")
	}
}

func TestCopyViewerSettings(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("STUB_LOG", log)
	hostTool(t, "dconf", `echo "$*" >>"$STUB_LOG"
if [ "$1" = dump ]; then echo settings; else cat >>"$STUB_LOG"; fi`)
	must(t, steps.System{}.CopyViewerSettings("aa-bb", "cc-dd"))
	got, err := os.ReadFile(log)
	must(t, err)
	if want := "dump /org/virt-manager/virt-manager/vms/aabb/\nload /org/virt-manager/virt-manager/vms/ccdd/\nsettings\n"; string(got) != want {
		t.Errorf("dconf calls = %q, want %q", got, want)
	}
	hostTool(t, "dconf", "exit 1")
	if err := (steps.System{}).CopyViewerSettings("aa-bb", "cc-dd"); err == nil {
		t.Error("a failed dconf dump gave no error")
	}
	t.Setenv("PATH", t.TempDir())
	if err := (steps.System{}).CopyViewerSettings("aa-bb", "cc-dd"); err != nil {
		t.Errorf("a host without dconf: %v", err)
	}
}
