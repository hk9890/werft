package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
)

func TestBuildVMRunTakesTheUserKeyFromConfig(t *testing.T) {
	for _, tt := range []struct {
		name, config, wantKey string
	}{
		{"default", "", "/home/u/.ssh/id_ed25519"},
		{"none", `user_key = ""`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rh := newRPHost(t)
			t.Setenv("HOME", "/home/u")
			dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "werft")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(tt.config), 0o600); err != nil {
				t.Fatal(err)
			}
			c := &cli{dial: func() (virt.Hypervisor, error) { return rh.fake, nil }, shell: openSSH, host: hostSystem}
			r, closeRun, err := c.newBuildVMRun("vm", true, io.Discard, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			defer closeRun()
			if r.UserKey != tt.wantKey {
				t.Errorf("UserKey = %q, want %q", r.UserKey, tt.wantKey)
			}
			root, err := state.Root()
			if err != nil {
				t.Fatal(err)
			}
			sshConfig, err := os.ReadFile(root.SSHConfig())
			if err != nil {
				t.Fatal(err)
			}
			hasUserKey := strings.Contains(string(sshConfig), `IdentityFile "/home/u/.ssh/id_ed25519"`)
			if hasUserKey != (tt.wantKey != "") {
				t.Errorf("ssh_config:\n%s", sshConfig)
			}
		})
	}
}

// TestStartDetached: the program reads the file it gets as stdin, writes to
// the log, has a session of its own, and does not get a file that werft
// inherited.
func TestStartDetached(t *testing.T) {
	dir := t.TempDir()
	fifo, program, input := filepath.Join(dir, "fifo"), filepath.Join(dir, "program"), filepath.Join(dir, "input")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	inherited, err := os.Create(filepath.Join(dir, "inherited"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = inherited.Close() }()
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, inherited.Fd(), syscall.F_SETFD, 0); errno != 0 {
		t.Fatal(errno)
	}
	script := "#!/bin/sh\necho logged\n{ cat; pwd; cut -d' ' -f6 /proc/$$/stat; echo $$; ls -l /proc/$$/fd | grep -c inherited; } > '" + fifo + "'\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, []byte("document\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.Open(input)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	log, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	if err := startDetached(program, stdin, log); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(fifo)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(lines) != 5 || lines[0] != "document" || lines[1] != "/" || lines[2] != lines[3] || lines[4] != "0" {
		t.Errorf("the program wrote %q, want the document, /, its own pid as session, and 0 inherited files", lines)
	}
	if logged, _ := os.ReadFile(log.Name()); string(logged) != "logged\n" {
		t.Errorf("log = %q", logged)
	}
	if err := startDetached(filepath.Join(dir, "none"), stdin, log); err == nil {
		t.Error("a program that does not exist started")
	}
}

// TestSSHAnswers: werft start types no disk password into a guest whose sshd
// runs, also when it refuses the werft key.
func TestSSHAnswers(t *testing.T) {
	for name, tt := range map[string]struct {
		ssh  string
		want bool
	}{
		"login":       {"*) exit 0;;", true},
		"refused key": {"*) echo 'tester@192.0.2.1: Permission denied (publickey).' >&2; exit 255;;", true},
		"no answer":   {"*) echo 'Connection refused' >&2; exit 255;;", false},
	} {
		t.Run(name, func(t *testing.T) {
			lh := newLifecycleHost(t)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			fakeSSH(t, tt.ssh)
			old := virt.DHCPLease{MAC: "52:54:00:00:00:01", IP: "192.0.2.1", Expiry: 10}
			lh.fake.AddDHCPLease("default", old)
			probe := sshAnswers(t.Context(), lh.fake, "vm1")
			if err := lh.fake.StartDomain("vm1"); err != nil {
				t.Fatal(err)
			}
			if probe() != (name == "login") {
				t.Error("at the address of the last boot, only a login shows the guest")
			}
			old.Expiry = 20
			lh.fake.AddDHCPLease("default", old)
			if got := probe(); got != tt.want {
				t.Errorf("sshAnswers = %v, want %v", got, tt.want)
			}
			lh.fake.FailOn("DHCPLeases", failure.New(failure.Failed, "damaged lease file"))
			probe = sshAnswers(t.Context(), lh.fake, "vm1")
			lh.fake.FailOn("DHCPLeases", nil)
			if got := probe(); got != tt.want {
				t.Errorf("after a failed read of the leases, sshAnswers = %v, want %v", got, tt.want)
			}
		})
	}
}
