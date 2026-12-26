package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

// wiredHost runs the commands that log in to a build VM, vm, with a fake
// guest and a fake host. It keeps the settings of each login.
type wiredHost struct {
	t      *testing.T
	fake   *virttest.Fake
	dir    state.Dir
	user   string
	logins []login
	// refuses makes sshd refuse every key until ssh-copy-id ran.
	refuses bool
	// hostUser and copiedKey are what the commands gave the host adapter.
	hostUser, copiedKey string
}

type login struct {
	shell guest.OpenSSH
	addr  guest.Addr
	cmd   string
}

func newWiredHost(t *testing.T) *wiredHost {
	t.Helper()
	rh := newRPHost(t)
	stubKeys(t)
	dir, err := state.Root()
	if err != nil {
		t.Fatal(err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for pool, path := range map[string]string{"default": "/img", "nvram": "/nvram"} {
		if err := virt.EnsurePool(rh.fake, pool, path); err != nil {
			t.Fatal(err)
		}
	}
	for pool, name := range map[string]string{"default": "vm.qcow2", "nvram": "vm_VARS.qcow2"} {
		if _, err := rh.fake.CreateVolume(pool, "<volume><name>"+name+"</name><capacity>1</capacity></volume>"); err != nil {
			t.Fatal(err)
		}
	}
	d, err := rh.fake.Domain("vm")
	if err != nil {
		t.Fatal(err)
	}
	nic := "<interface type='network'><mac address='52:54:00:00:00:01'/><source network='default'/></interface></devices>"
	xml := strings.NewReplacer("</devices>", nic, "<name>vm</name>", "<name>vm</name><uuid>"+d.UUID+"</uuid>").Replace(rpVM)
	if _, err := rh.fake.DefineDomain(xml); err != nil {
		t.Fatal(err)
	}
	rh.fake.AddDHCPLease("default", virt.DHCPLease{MAC: "52:54:00:00:00:01", IP: "192.168.122.5"})
	return &wiredHost{t: t, fake: rh.fake, dir: dir, user: u.Username}
}

func (wh *wiredHost) run(args ...string) result {
	var out, errOut bytes.Buffer
	c := &cli{
		stdin: strings.NewReader(""), stdout: &out, stderr: &errOut,
		dial:    func() (virt.Hypervisor, error) { return wh.fake, nil },
		shell:   func(o guest.OpenSSH) guest.Shell { return wiredShell{o, wh} },
		host:    func(user string, _ io.Writer) pipeline.Host { wh.hostUser = user; return wiredTools{wh: wh} },
		secrets: keyring("pw"),
	}
	code := c.run(args)
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

// wiredShell is the guest of the domain that started last, an Ubuntu without
// disk encryption.
type wiredShell struct {
	settings guest.OpenSSH
	wh       *wiredHost
}

func (s wiredShell) Run(_ context.Context, addr guest.Addr, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	s.wh.logins = append(s.wh.logins, login{s.settings, addr, cmd})
	if s.wh.refuses {
		_, _ = io.WriteString(stderr, "Permission denied (publickey).\n")
		return errors.New("exit status 255")
	}
	var started string
	for _, c := range s.wh.fake.Calls() {
		if name, ok := strings.CutPrefix(c, "StartDomain "); ok {
			started = name
		}
	}
	switch {
	case addr.User == "root" && strings.HasPrefix(cmd, "sh -c"):
		_, _ = io.WriteString(stdout, "259\n")
		s.wh.fake.SetState(started, virt.StateShutOff)
	case strings.Contains(cmd, "grep -qx crypt"):
		return &guest.ExitError{Code: 1}
	case strings.HasPrefix(cmd, "systemctl --version"):
		_, _ = io.WriteString(stdout, "259\n")
	case strings.Contains(cmd, "systemctl poweroff"):
		s.wh.fake.SetState(started, virt.StateShutOff)
	}
	return nil
}

// wiredTools panics on every host tool but ssh-copy-id: the recipe and
// prepare of these tests use no other.
type wiredTools struct {
	pipeline.Host
	wh *wiredHost
}

func (h wiredTools) CopySSHKey(_ guest.Addr, pubkey string) error {
	h.wh.copiedKey, h.wh.refuses = pubkey, false
	return nil
}

const wiredPassword = "[guest_password]\nkeyring = { service = \"werft\", username = \"tester\" }\n"

func (wh *wiredHost) recipe(steps ...string) string {
	wh.t.Helper()
	path := filepath.Join(wh.t.TempDir(), "recipe.toml")
	if err := os.WriteFile(path, []byte(wiredPassword+"[[steps]]\n"+strings.Join(steps, "\n[[steps]]\n")+"\n"), 0o600); err != nil {
		wh.t.Fatal(err)
	}
	return path
}

// TestProvisionWiring: provision logs in as the user with the werft
// ssh_config, and the host adapter gets that user.
func TestProvisionWiring(t *testing.T) {
	wh := newWiredHost(t)
	if err := wh.fake.CreateSnapshot("vm", "provision-base", ""); err != nil {
		t.Fatal(err)
	}
	r := wh.run("provision", "--recipe", wh.recipe(`type = "reset"`, `type = "boot"`, `type = "wait-ssh"`, `type = "verify-guest-password"`, "type = \"run\"\ncommand = \"echo hello\"", `type = "poweroff"`), "vm")
	if r.code != 0 || r.stdout != "vm is ready\n" {
		t.Fatalf("provision = %+v", r)
	}
	if !slices.ContainsFunc(wh.logins, func(l login) bool { return strings.Contains(l.cmd, "echo hello") }) {
		t.Errorf("the run step reached no guest: %+v", wh.logins)
	}
	for _, l := range wh.logins {
		if want := (guest.OpenSSH{Config: wh.dir.SSHConfig()}); l.shell != want || l.addr != (guest.Addr{User: wh.user, Host: "192.168.122.5"}) {
			t.Errorf("login %+v at %s, want %+v as %s", l.shell, l.addr, want, wh.user)
		}
	}
	if wh.hostUser != wh.user {
		t.Errorf("the host adapter got the user %q, want %q", wh.hostUser, wh.user)
	}
}

// TestPrepareWiring: prepare copies the public werft key, and asks with the
// werft key alone whether the guest accepts it.
func TestPrepareWiring(t *testing.T) {
	wh := newWiredHost(t)
	wh.refuses = true
	r := wh.run("prepare", "--recipe", wh.recipe(`type = "boot"`), "vm")
	if r.code != 0 || r.stdout != "vm is prepared\n" {
		t.Fatalf("prepare = %+v", r)
	}
	if want := wh.dir.SSHKey() + ".pub"; wh.copiedKey != want {
		t.Errorf("ssh-copy-id got %q, want %q", wh.copiedKey, want)
	}
	keyOnly := 0
	for _, l := range wh.logins {
		if l.shell.KeyOnly {
			keyOnly++
		}
		if l.shell.Config != wh.dir.SSHConfig() || l.addr.User != wh.user {
			t.Errorf("login %+v at %s, want the werft ssh_config as %s", l.shell, l.addr, wh.user)
		}
	}
	if keyOnly != 1 {
		t.Errorf("%d logins with the werft key alone, want one", keyOnly)
	}
	if names, _ := wh.fake.Snapshots("vm"); !slices.Equal(names, []string{"provision-base"}) {
		t.Errorf("reset points = %q", names)
	}
}

// TestSealRefusesAPairWithoutAReadablePublicKey: seal could not remove the
// werft key from the image. Without a key pair there is nothing to remove,
// which TestSealWiring covers.
func TestSealRefusesAPairWithoutAReadablePublicKey(t *testing.T) {
	for name, pub := range map[string]string{"missing": "", "empty": "\n", "damaged": "ssh-ed25519 AAA=broken tester"} {
		wh := newWiredHost(t)
		if err := wh.fake.CreateSnapshot("vm", "provision-base", ""); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(string(wh.dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wh.dir.SSHKey(), []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
		if pub != "" {
			if err := os.WriteFile(wh.dir.SSHKey()+".pub", []byte(pub), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		r := wh.run("seal", "--yes", "vm", "provision-base")
		if r.code != 1 || !strings.Contains(r.stderr, "ssh-keygen -y -f "+wh.dir.SSHKey()) {
			t.Errorf("%s: seal = %+v, want failed with the command that repairs it", name, r)
		}
		if slices.ContainsFunc(wh.fake.Calls(), func(c string) bool { return strings.HasPrefix(c, "RevertSnapshot ") }) {
			t.Errorf("%s: seal reset the build VM", name)
		}
	}
}

// TestSealWiring: seal logs in as root over vsock with a key and an
// ssh_config of its own, which are gone after the run.
func TestSealWiring(t *testing.T) {
	wh := newWiredHost(t)
	if err := wh.fake.CreateSnapshot("vm", "provision-base", ""); err != nil {
		t.Fatal(err)
	}
	r := wh.run("seal", "--yes", "vm", "provision-base")
	if r.code != 0 || !strings.Contains(r.stdout, "sealed: image vm, tier plain") {
		t.Fatalf("seal = %+v", r)
	}
	if len(wh.logins) == 0 {
		t.Fatal("seal logged in to no guest")
	}
	for _, l := range wh.logins {
		if !l.shell.KeepAlive || l.shell.Config == wh.dir.SSHConfig() || l.addr.User != "root" || !strings.HasPrefix(l.addr.Host, "vsock/") {
			t.Errorf("login %+v at %s, want root over vsock with the ssh_config of the seal", l.shell, l.addr)
		}
		if _, err := os.Stat(l.shell.Config); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the seal left %s: %v", l.shell.Config, err)
		}
	}
}
