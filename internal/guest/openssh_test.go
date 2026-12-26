package guest_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/guest"
)

// fakeSSH puts an ssh on PATH that writes its arguments and stdin to stdout
// and exits with $SSH_EXIT, after $SSH_SLEEP seconds.
func fakeSSH(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$*\"\ncat\nsleep \"${SSH_SLEEP:-0}\"\nexit \"${SSH_EXIT:-0}\"\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_EXIT", "")
	t.Setenv("SSH_SLEEP", "")
}

func TestOpenSSHRun(t *testing.T) {
	fakeSSH(t)
	o := guest.OpenSSH{Config: "/state/ssh_config"}
	addr := guest.Addr{User: "u", Host: "vsock/7"}
	var out bytes.Buffer
	if err := o.Run(context.Background(), addr, "cat >/dev/null", guest.Line("s3cr%t"), &out, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "-F /state/ssh_config u@vsock/7 -- cat >/dev/null\ns3cr%t\n" {
		t.Errorf("ssh got %q", out.String())
	}

	out.Reset()
	if err := o.Run(context.Background(), addr, "true", nil, &out, &out); err != nil || out.String() != "-F /state/ssh_config u@vsock/7 -- true\n" {
		t.Errorf("a nil stdin: %q, %v", out.String(), err)
	}
}

func TestOpenSSHRunTellsTheCommandFromTheConnection(t *testing.T) {
	fakeSSH(t)
	o := guest.OpenSSH{Config: "/state/ssh_config"}
	addr := guest.Addr{User: "u", Host: "192.0.2.1"}

	t.Setenv("SSH_EXIT", "3")
	var exit *guest.ExitError
	if err := o.Run(context.Background(), addr, "false", nil, &bytes.Buffer{}, &bytes.Buffer{}); !errors.As(err, &exit) || exit.Code != 3 {
		t.Errorf("a failed command: %v", err)
	}

	t.Setenv("SSH_EXIT", "255")
	err := o.Run(context.Background(), addr, "true", nil, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || errors.As(err, &exit) || !strings.Contains(err.Error(), "ssh u@192.0.2.1") {
		t.Errorf("a failed connection: %v", err)
	}
}

func TestOpenSSHRunStopsWithItsContext(t *testing.T) {
	fakeSSH(t)
	t.Setenv("SSH_SLEEP", "30")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := guest.OpenSSH{Config: "/c"}.Run(ctx, guest.Addr{User: "u", Host: "h"}, "true", nil, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("a cancelled ssh succeeded")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("ssh ran %v after its context ended", d)
	}
}

func TestLoginPause(t *testing.T) {
	var got []time.Duration
	for attempt := 1; attempt <= 6; attempt++ {
		got = append(got, guest.LoginPause(attempt))
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second, 8 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pauses = %v, want %v", got, want)
			break
		}
	}
}

// TestWriteHostConfig asks ssh how it resolves the lease name with the
// config.
func TestWriteHostConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh_config")
	if err := guest.WriteHostConfig(path, "abc123", guest.Addr{User: "tester", Host: "vsock/7"}, "/leases/abc123/id_ed25519"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ssh", "-G", "-F", path, "abc123").Output()
	if err != nil {
		t.Skipf("no ssh -G: %v", err)
	}
	for _, line := range []string{"hostname vsock/7", "user tester", "identityfile /leases/abc123/id_ed25519", "identitiesonly yes",
		"proxycommand " + guest.SSHProxy + " %h %p", "proxyusefdpass yes"} {
		if !strings.Contains(string(out), line+"\n") {
			t.Errorf("ssh -G lacks %q:\n%s", line, out)
		}
	}
}

// TestKeepAliveIsForTCP asks ssh how it resolves each path: a TCP session ends
// when its peer goes silent, and a vsock session keeps its behavior.
func TestKeepAliveIsForTCP(t *testing.T) {
	dir := t.TempDir()
	config, host := filepath.Join(dir, "ssh_config"), filepath.Join(dir, "host_config")
	if err := guest.WriteConfig(config, "/state/id_ed25519"); err != nil {
		t.Fatal(err)
	}
	resolve := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("ssh", append([]string{"-G"}, args...)...).Output()
		if err != nil {
			t.Skipf("no ssh -G: %v", err)
		}
		return string(out)
	}
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"seal at an IP", guest.OpenSSH{Config: config, KeepAlive: true}.Args(guest.Addr{User: "root", Host: "192.0.2.1"}, ""), true},
		{"seal at vsock", guest.OpenSSH{Config: config, KeepAlive: true}.Args(guest.Addr{User: "root", Host: "vsock/7"}, ""), false},
		{"build VM at an IP", guest.OpenSSH{Config: config}.Args(guest.Addr{User: "tester", Host: "192.0.2.1"}, ""), false},
	}
	for _, tt := range tests {
		got := resolve(tt.args...)
		if has := strings.Contains(got, "serveraliveinterval 15\n") && strings.Contains(got, "serveralivecountmax 4\n"); has != tt.want {
			t.Errorf("%s: keepalive %v, want %v ", tt.name, has, tt.want)
		}
	}
	for addr, want := range map[string]bool{"192.0.2.1": true, "vsock/7": false} {
		if err := guest.WriteHostConfig(host, "abc123", guest.Addr{User: "tester", Host: addr}, "/k"); err != nil {
			t.Fatal(err)
		}
		got := resolve("-F", host, "abc123")
		if has := strings.Contains(got, "serveraliveinterval 15\n"); has != want {
			t.Errorf("lease at %s: keepalive %v, want %v", addr, has, want)
		}
	}
}

// TestWriteHostConfigKeepsAKeyPathWhole: a state directory with a space or
// a % gives a key path that ssh, unquoted, refuses with the whole config,
// and ssh reads a " or a \ in it as a quote or an escape.
func TestWriteHostConfigKeepsAKeyPathWhole(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	path := filepath.Join(t.TempDir(), "ssh_config")
	key := `/home/u/My "State"\x/werft/leases/abc123/id%1`
	if err := guest.WriteHostConfig(path, "abc123", guest.Addr{User: "tester", Host: "vsock/7"}, key); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ssh", "-G", "-F", path, "abc123").CombinedOutput()
	if err != nil {
		t.Fatalf("ssh -G: %v\n%s", err, out)
	}
	// ssh -G prints the path in config form, with % doubled again.
	if !strings.Contains(string(out), `identityfile /home/u/My "State"\x/werft/leases/abc123/id%%1`+"\n") {
		t.Errorf("ssh -G lacks the identityfile %s:\n%s", key, out)
	}
}

// TestCommandCanBePasted: a state directory with a space stays one word.
func TestCommandCanBePasted(t *testing.T) {
	addr := guest.Addr{User: "tester", Host: "vsock/7"}
	for config, want := range map[string]string{
		"/state/ssh_config":    "ssh -F /state/ssh_config tester@vsock/7",
		"/my state/ssh_config": "ssh -F '/my state/ssh_config' tester@vsock/7",
	} {
		if got := (guest.OpenSSH{Config: config}).Command(addr); got != want {
			t.Errorf("Command = %s, want %s", got, want)
		}
	}
}

func otherKey(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "other")
	if err := guest.EnsureKey(path); err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

func TestPublicKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if got, err := guest.PublicKey(path); err != nil || got != "" {
		t.Errorf("PublicKey without a pair = %q, %v, want none", got, err)
	}
	if err := guest.EnsureKey(path); err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(strings.TrimSpace(string(line)), " werft")
	if got, err := guest.PublicKey(path); err != nil || got != want {
		t.Errorf("PublicKey = %q, %v, want %q", got, err, want)
	}

	repair := "make it again with ssh-keygen -y -f " + path
	for name, pub := range map[string]string{
		"empty": "", "cut to a prefix": "ssh-ed25519 AAAA", "cut": want[:len(want)-8], "of another type": strings.Replace(want, "ssh-ed25519", "ssh-rsa", 1),
		"below a comment": "# werft key\n" + string(line), "of another key": otherKey(t),
	} {
		if err := os.WriteFile(path+".pub", []byte(pub), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := guest.PublicKey(path); err == nil || !strings.Contains(err.Error(), repair) {
			t.Errorf("PublicKey of a file that is %s = %q, %v, want the repair", name, got, err)
		}
	}

	if err := os.WriteFile(path+".pub", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := guest.PublicKey(path); err == nil || strings.Contains(err.Error(), repair) || !strings.Contains(err.Error(), "backup") {
		t.Errorf("PublicKey of a damaged lone public half = %q, %v, want a repair without the private half", got, err)
	}

	for _, name := range []string{path, path + ".pub"} {
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), name); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := guest.PublicKey(path); err == nil {
		t.Errorf("PublicKey of links that lead nowhere = %q, want an error", got)
	}
}
