package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virttest"
)

// lifecycleVM has its disk in the default pool and its NVRAM in nvramDir.
func lifecycleVM(nvramDir string) string {
	return `<domain type='kvm'><name>vm1</name><os><type>hvm</type>
<loader readonly='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE_4M.fd</loader>
<nvram format='raw'>` + nvramDir + `/vm1_VARS.fd</nvram></os><devices>
<disk type='file' device='disk'><driver name='qemu' type='qcow2'/><source file='/img/vm1.qcow2'/><target dev='vda'/></disk>
<interface type='network'><mac address='52:54:00:00:00:01'/><source network='default'/></interface>
</devices></domain>`
}

type lifecycleHost struct {
	fake     *virttest.Fake
	nvramDir string
	viewed   []string
	viewErr  error
	// lease is the DHCP lease the guest takes during the first wait.
	lease *virt.DHCPLease
	// secrets is the keyring and pass of the host; screen makes prompt the
	// console, so start can type a disk password.
	secrets secret.Store
	screen  bool
	prompt  virttest.PromptScreen
	// tty makes stdin a terminal whose answer is answer, else answerErr.
	tty       bool
	answer    string
	answerErr error
	// keysAtView is the number of keys sent before each viewer opened.
	keysAtView []int
	// sshAnswersAt is the number of screenshots from which the probe of
	// start sees an open disk, 0 for never. oldViewer is a viewer window
	// that an earlier run left open.
	sshAnswersAt int
	oldViewer    bool
	// started is each program that startDetached got, with its stdin;
	// startErr is what the next start returns.
	started  []startedProgram
	startErr error
}

type startedProgram struct{ path, stdin string }

func newLifecycleHost(t *testing.T) *lifecycleHost {
	t.Helper()
	f := virttest.New()
	if err := virt.EnsurePool(f, "default", "/img"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateVolume("default", "<volume><name>vm1.qcow2</name><capacity unit='G'>20</capacity></volume>"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := f.DefineDomain(lifecycleVM(dir)); err != nil {
		t.Fatal(err)
	}
	return &lifecycleHost{fake: f, nvramDir: dir, secrets: keyring(""), prompt: virttest.PromptScreen{Fake: f}}
}

func (lh *lifecycleHost) setLUKS(t *testing.T) {
	t.Helper()
	if err := lh.fake.SetDomainDescription("vm1", "vm: the disk asks for the guest password at boot"); err != nil {
		t.Fatal(err)
	}
}

func (lh *lifecycleHost) run(args ...string) result {
	var out, errOut bytes.Buffer
	c := &cli{
		stdin: strings.NewReader(""), stdout: &out, stderr: &errOut,
		dial: func() (virt.Hypervisor, error) {
			if lh.screen {
				return &lh.prompt, nil
			}
			return lh.fake, nil
		},
		shell:   openSSH,
		secrets: lh.secrets,
		sleep: func(time.Duration) {
			if lh.lease != nil {
				lh.fake.AddDHCPLease("default", *lh.lease)
				lh.lease = nil
			}
		},
		tty:        lh.tty,
		readSecret: func() (string, error) { return lh.answer, lh.answerErr },
		openViewer: func(domain string) error {
			lh.keysAtView = append(lh.keysAtView, len(lh.fake.SentKeys(domain)))
			lh.viewed = append(lh.viewed, domain)
			return lh.viewErr
		},
		startDetached: func(program string, stdin, _ *os.File) error {
			if lh.startErr != nil {
				return lh.startErr
			}
			doc, err := io.ReadAll(stdin)
			lh.started = append(lh.started, startedProgram{program, string(doc)})
			return err
		},
		earlierViewer: func(string) bool { return lh.oldViewer },
		diskOpened: func(context.Context, virt.Hypervisor, string) func() bool {
			return func() bool { return lh.sshAnswersAt > 0 && lh.prompt.Shots >= lh.sshAnswersAt }
		},
	}
	code := c.run(args)
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

// keyring is a keyring with one item, service=werft username=tester, and an
// empty pass. An empty keyring gives nothing, so no test reads the host's.
type keyring string

func (k keyring) Lookup(attributes map[string]string) (string, error) {
	if k != "" && secret.Attributes(attributes) == "service=werft username=tester" {
		return string(k), nil
	}
	return "", failure.New(failure.SecretUnavailable, "no item")
}

func (keyring) Show(entry string) (string, error) {
	return "", failure.New(failure.SecretUnavailable, "pass show %s failed", entry)
}

// addLease puts a lease of owner agent made at created into the fake: its
// overlay, its domain with lease metadata, and its lease directory with an
// ssh_config.
func addLease(t *testing.T, lh *lifecycleHost, id string, created time.Time) string {
	t.Helper()
	return addOwnedLease(t, lh, id, "agent", created)
}

// addOwnedLease is addLease with the owner.
func addOwnedLease(t *testing.T, lh *lifecycleHost, id, owner string, created time.Time) string {
	t.Helper()
	name := "werft-vm-plain-" + id
	if _, err := lh.fake.CreateVolume("default", "<volume><name>"+name+".qcow2</name><capacity>1</capacity></volume>"); err != nil {
		t.Fatal(err)
	}
	dir, err := state.Root()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lh.fake.DefineDomain(`<domain type='kvm'><name>` + name + `</name><metadata><werft:lease xmlns:werft='` + lease.Namespace + `'>` +
		`<werft:owner>` + owner + `</werft:owner><werft:created>` + created.UTC().Format(time.RFC3339) + `</werft:created>` +
		`<werft:expiry>` + created.Add(lease.Lifetime).UTC().Format(time.RFC3339) + `</werft:expiry><werft:stock>vm-plain-20261102</werft:stock>` +
		`<werft:state>` + string(dir) + `</werft:state></werft:lease></metadata><devices><disk type='file' device='disk'><driver name='qemu' type='qcow2'/>` +
		`<source file='/img/` + name + `.qcow2'/><target dev='vda'/></disk></devices></domain>`); err != nil {
		t.Fatal(err)
	}
	lh.fake.SetState(name, virt.StateRunning)
	if err := os.MkdirAll(dir.Lease(id), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := guest.WriteHostConfig(filepath.Join(dir.Lease(id), "ssh_config"), id, guest.Addr{User: "tester", Host: "vsock/7"}, "key"); err != nil {
		t.Fatal(err)
	}
	return name
}

// setClock makes clock now until the test ends.
func setClock(t *testing.T, now time.Time) {
	old := clock
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = old })
}

// fakeSSH puts an ssh in PATH that stands for the guest: body handles the
// remote command in $last, and what it does not handle runs on this host, with
// an empty home and a user manager that has no variables.
func fakeSSH(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nfor last; do :; done\ncase $last in\n" + body + "\nesac\nexec sh -c \"$last\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
}

// stubKeys makes a public key in place of each key pair until the test ends.
func stubKeys(t *testing.T) {
	saved := guestEnsureKey
	guestEnsureKey = func(path string) error { return os.WriteFile(path+".pub", []byte("ssh-ed25519 AAAA test"), 0o600) }
	t.Cleanup(func() { guestEnsureKey = saved })
}
