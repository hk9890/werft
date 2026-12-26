package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/guest"
	"github.com/hk9890/werft/internal/guestboot"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/secret"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/steps"
	"github.com/hk9890/werft/internal/virt"
	"github.com/hk9890/werft/internal/virt/libvirt"
)

// guestDir is where upload puts files in a guest. A boot empties it.
const guestDir = "/tmp/werft-provision"

// buildVMRun wires the hypervisor, shell and host of c into a run on build VM
// name. It takes
// the domain locks of name and of its clone, and writes the werft
// ssh_config. close releases what it holds.
func (c *cli) buildVMRun(name string, yes bool, out io.Writer) (r *pipeline.Run, close func(), err error) {
	return c.newBuildVMRun(name, yes, out, prompter{c}, true)
}

// newBuildVMRun is buildVMRun with the prompter p. Without lock it takes no
// lock: a batch holds the locks of its build VMs from its preflight to the
// end of their runs, across several runs and connections.
func (c *cli) newBuildVMRun(name string, yes bool, out io.Writer, p pipeline.Prompter, lock bool) (r *pipeline.Run, close func(), err error) {
	h, err := c.hypervisor()
	if err != nil {
		return nil, nil, err
	}
	var closers []func()
	close = func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	closers = append(closers, func() { _ = h.Close() })
	fail := func(err error) (*pipeline.Run, func(), error) {
		close()
		return nil, nil, err
	}
	if _, err := h.Domain(name); err != nil {
		return fail(err)
	}
	dir, err := state.Root()
	if err != nil {
		return fail(err)
	}
	if lock {
		unlock, err := lockBuildVM(dir, name)
		if err != nil {
			return fail(err)
		}
		closers = append(closers, unlock)
	}
	u, err := user.Current()
	if err != nil {
		return fail(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		return fail(err)
	}
	var userKeys []string
	if cfg.UserKey != "" {
		userKeys = append(userKeys, cfg.UserKey)
	}
	if err := guest.WriteConfig(dir.SSHConfig(), dir.SSHKey(), userKeys...); err != nil {
		return fail(failure.Wrap(failure.Failed, err, "write %s", dir.SSHConfig()))
	}
	r = (&pipeline.Run{
		Session: guestboot.Session{
			H: h, Shell: c.shell(guest.OpenSSH{Config: dir.SSHConfig()}), Out: out, Domain: name,
		},
		KeyShell:  c.shell(guest.OpenSSH{Config: dir.SSHConfig(), KeyOnly: true}),
		Host:      c.host(u.Username, out),
		Secrets:   c.secretStore(),
		Prompter:  p,
		Yes:       yes,
		BuildVM:   name,
		User:      u.Username,
		GuestDir:  guestDir,
		SSHConfig: dir.SSHConfig(),
		SSHKey:    dir.SSHKey(),
		UserKey:   cfg.UserKey,
		Families:  cfg.Families,
		Addr:      guest.Addr{User: u.Username},
	}).Init()
	return r, close, nil
}

// lockBuildVM takes the domain locks of build VM name and of its clone.
// unlock releases them.
func lockBuildVM(dir state.Dir, name string) (unlock func(), err error) {
	var held []*state.Lock
	unlock = func() {
		for _, l := range held {
			_ = l.Release()
		}
	}
	for _, d := range []string{name, name + resetpoint.FullSuffix} {
		l, err := dir.LockDomain(d)
		if err != nil {
			unlock()
			return nil, err
		}
		held = append(held, l)
	}
	return unlock, nil
}

func dialLibvirt() (virt.Hypervisor, error) { return libvirt.Dial() }

func openSSH(o guest.OpenSSH) guest.Shell { return o }

func hostSystem(user string, out io.Writer) pipeline.Host { return steps.System{User: user, Out: out} }

// leaseShell logs in with the ssh_config of a lease.
func (c *cli) leaseShell(config string) guest.Shell { return c.shell(guest.OpenSSH{Config: config}) }

// rootShell is a shell that logs in as root with a new key pair, and the
// public half of the key. The seal gives it to the guest as a credential.
// cleanup removes the key.
func (c *cli) rootShell() (sh guest.Shell, pubkey string, cleanup func(), err error) {
	tmp, err := os.MkdirTemp("", "werft-seal-")
	if err != nil {
		return nil, "", nil, failure.Wrap(failure.Failed, err, "create a directory for the seal key")
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	key, config := filepath.Join(tmp, "id_ed25519"), filepath.Join(tmp, "ssh_config")
	if err := guestEnsureKey(key); err != nil {
		cleanup()
		return nil, "", nil, failure.Wrap(failure.Failed, err, "create the seal key")
	}
	pub, err := os.ReadFile(key + ".pub")
	if err == nil {
		err = guest.WriteConfig(config, key)
	}
	if err != nil {
		cleanup()
		return nil, "", nil, failure.Wrap(failure.Failed, err, "set up the seal key")
	}
	return c.shell(guest.OpenSSH{Config: config, KeepAlive: true}), strings.TrimSpace(string(pub)), cleanup, nil
}

// openViewer opens virt-viewer in a session of its own, so the window
// outlives werft. Over SSH to the host there is no display, and the viewer
// would fail without a word.
func openViewer(domain string) error {
	host := steps.System{}
	if !host.HasDisplay() {
		return errors.New("no display here")
	}
	_, err := host.OpenViewer(domain, false)
	return err
}

var guestEnsureKey = guest.EnsureKey

// secretStore is the keyring and pass of the host, unless a test set
// c.secrets.
func (c *cli) secretStore() secret.Store {
	if c.secrets == nil {
		return secret.Host{}
	}
	return c.secrets
}

// prompter asks at the terminal of the cli.
type prompter struct{ c *cli }

func (p prompter) Confirm(question string) error { return p.c.confirm(false, question) }

func (p prompter) HasTerminal() bool { return p.c.tty }

func (p prompter) ReadSecret(prompt string) (string, error) {
	if !p.c.tty {
		return "", failure.New(failure.SecretUnavailable, "%s: stdin is no terminal to ask on", prompt)
	}
	_, _ = io.WriteString(p.c.stderr, prompt+": ")
	v, err := p.c.readSecret()
	_, _ = io.WriteString(p.c.stderr, "\n")
	if err != nil {
		return "", failure.Wrap(failure.SecretUnavailable, err, "%s", prompt)
	}
	return v, nil
}

// batchPrompter is the prompter of the preflight of a batch. It asks each
// secret twice, because the batch reads it once for all its runs, and it
// keeps the questions the person confirmed.
type batchPrompter struct {
	prompter
	confirmed map[string]bool
}

func (p batchPrompter) Confirm(question string) error {
	if err := p.prompter.Confirm(question); err != nil {
		return err
	}
	p.confirmed[question] = true
	return nil
}

func (p batchPrompter) ReadSecret(prompt string) (string, error) {
	return secret.Twice{Terminal: p.prompter}.ReadSecret(prompt)
}

// batchRunPrompter is the prompter of a run in a batch. It accepts only the
// questions the preflight confirmed: the person may be gone by then. A
// question that only the run's checks queue, such as for a VM started since
// the preflight, fails the run before it changes anything.
type batchRunPrompter struct{ batchPrompter }

func (p batchRunPrompter) Confirm(question string) error {
	if p.confirmed[question] {
		return nil
	}
	return failure.New(failure.Conflict, "%s: this came up after the batch asked its questions, so nothing changed; run werft provision for this VM again", question)
}

// sshAnswers makes the probe of werft start: true when sshd in the build VM
// domain lets the user in with the werft ssh_config, as the boot step of
// provision asks. The disk is then open already. A missing ssh_config, as
// before the first provision, gives false.
func sshAnswers(ctx context.Context, h virt.Hypervisor, domain string) func() bool {
	return func() bool {
		dir, err := state.Root()
		if err != nil {
			return false
		}
		u, err := user.Current()
		if err != nil {
			return false
		}
		sh := guest.OpenSSH{Config: dir.SSHConfig()}
		cid, ips := virt.DomainAddresses(h, domain)
		for _, host := range append([]string{cid}, ips...) {
			if host != "" && sh.Run(ctx, guest.Addr{User: u.Username, Host: host}, "true", nil, io.Discard, io.Discard) == nil {
				return true
			}
		}
		return false
	}
}

// startDetached starts program in a session of its own, so a signal to werft
// or its caller does not reach it. It runs in /, because the directory of the
// caller can be a worktree that goes away. It gets no other file that werft
// inherited: a caller that waits for the end of a pipe or of a flock would
// wait for program too.
func startDetached(program string, stdin, log *os.File) error {
	inherited, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	for _, e := range inherited {
		if fd, _ := strconv.Atoi(e.Name()); fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
	c := exec.Command(program)
	c.Dir = "/"
	c.Stdin, c.Stdout, c.Stderr = stdin, log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}
