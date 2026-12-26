package guest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/state"
)

// SSHProxy connects ssh to an AF_VSOCK address.
const SSHProxy = "/usr/lib/systemd/systemd-ssh-proxy"

// OpenSSH runs commands with the OpenSSH client and the ssh_config at
// Config, which WriteConfig writes. The user's own ssh_config never applies,
// so its SendEnv LC_* does not hand the host's locale to a guest without it.
// KeyOnly offers the werft key alone, so a login tells whether the guest
// accepts it. KeepAlive makes ssh end a session at a TCP address whose peer
// went silent; a vsock address keeps its behavior.
type OpenSSH struct {
	Config    string
	KeyOnly   bool
	KeepAlive bool
}

// A guest that dies sends no FIN or RST, so without these ssh waits for the
// TCP keepalive of the host, about two hours.
const (
	serverAliveInterval = 15
	serverAliveCountMax = 4
)

// LoginPause is the pause after the attempt-th SSH login of a wait that
// failed: 1s, then doubling up to 8s. The attempts stay few on purpose: sshd
// (PerSourcePenalties, OpenSSH 9.8 and later) refuses every connection from
// a source whose failed and unauthenticated ones add up.
func LoginPause(attempt int) time.Duration {
	return time.Second << min(attempt-1, 3)
}

// keyOnlyTag selects the werft key alone in the werft ssh_config.
const keyOnlyTag = "werft-key-only"

func (o OpenSSH) Run(ctx context.Context, addr Addr, cmd string, stdin io.Reader, stdout, stderr io.Writer) error {
	c := exec.CommandContext(ctx, "ssh", o.Args(addr, cmd)...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	// When ctx ends, ssh is killed; a child of it, such as the proxy, can
	// still hold its output open. Wait gives up on that after the delay.
	c.WaitDelay = time.Second
	err := c.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() != 255 {
		return &ExitError{Code: exit.ExitCode()}
	}
	if err != nil {
		return fmt.Errorf("ssh %s: %w", addr, err)
	}
	return nil
}

// Args are the ssh arguments that run cmd at addr; without cmd they open a
// login shell.
func (o OpenSSH) Args(addr Addr, cmd string) []string {
	args := []string{"-F", o.Config}
	if o.KeyOnly {
		args = append(args, "-P", keyOnlyTag)
	}
	if o.KeepAlive && !strings.HasPrefix(addr.Host, "vsock/") {
		args = append(args, "-o", fmt.Sprintf("ServerAliveInterval=%d", serverAliveInterval),
			"-o", fmt.Sprintf("ServerAliveCountMax=%d", serverAliveCountMax))
	}
	args = append(args, addr.String())
	if cmd != "" {
		args = append(args, "--", cmd)
	}
	return args
}

// Command is the ssh command line a person runs to reach addr.
func (o OpenSSH) Command(addr Addr) string {
	words := []string{"ssh"}
	for _, a := range o.Args(addr, "") {
		words = append(words, Word(a))
	}
	return strings.Join(words, " ")
}

// WriteConfig writes the werft ssh_config to path: it offers the werft key
// at key, then userKeys, and no other key of the SSH agent. Logins are few
// on purpose: each refused key counts toward sshd's MaxAuthTries, and sshd
// (PerSourcePenalties) resets every connection from a source whose failed
// ones add up. Host keys are not checked: a reset or a clone brings new ones
// on every run.
func WriteConfig(path, key string, userKeys ...string) error {
	var b strings.Builder
	b.WriteString("# Written by werft on every run.\n")
	b.WriteString("Host vsock/*\n")
	fmt.Fprintf(&b, "  ProxyCommand %s %%h %%p\n", SSHProxy)
	b.WriteString("  ProxyUseFdpass yes\n")
	b.WriteString("Host *\n")
	fmt.Fprintf(&b, "  IdentityFile %s\n", configArg(key))
	b.WriteString("  IdentitiesOnly yes\n")
	b.WriteString("  BatchMode yes\n")
	b.WriteString("  ConnectTimeout 5\n")
	b.WriteString("  StrictHostKeyChecking no\n")
	b.WriteString("  UserKnownHostsFile /dev/null\n")
	b.WriteString("  LogLevel ERROR\n")
	fmt.Fprintf(&b, "Match !tagged %s\n", keyOnlyTag)
	for _, k := range userKeys {
		fmt.Fprintf(&b, "  IdentityFile %s\n", configArg(k))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return state.WriteAtomic(path, []byte(b.String()))
}

// WriteHostConfig writes an ssh_config to path that reaches addr under the
// name alias, with key alone. Host keys are not checked: each lease makes
// new ones at its first boot.
func WriteHostConfig(path, alias string, addr Addr, key string) error {
	var b strings.Builder
	b.WriteString("# Written by werft for one lease.\n")
	fmt.Fprintf(&b, "Host %s\n", alias)
	fmt.Fprintf(&b, "  HostName %s\n", addr.Host)
	fmt.Fprintf(&b, "  User %s\n", addr.User)
	if strings.HasPrefix(addr.Host, "vsock/") {
		fmt.Fprintf(&b, "  ProxyCommand %s %%h %%p\n", SSHProxy)
		b.WriteString("  ProxyUseFdpass yes\n")
	} else {
		fmt.Fprintf(&b, "  ServerAliveInterval %d\n  ServerAliveCountMax %d\n", serverAliveInterval, serverAliveCountMax)
	}
	fmt.Fprintf(&b, "  IdentityFile %s\n", configArg(key))
	b.WriteString("  IdentitiesOnly yes\n")
	b.WriteString("  BatchMode yes\n")
	b.WriteString("  ConnectTimeout 5\n")
	b.WriteString("  StrictHostKeyChecking no\n")
	b.WriteString("  UserKnownHostsFile /dev/null\n")
	b.WriteString("  LogLevel ERROR\n")
	return state.WriteAtomic(path, []byte(b.String()))
}

// EnsureKey creates the ed25519 key pair at path unless it exists.
func EnsureKey(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "werft", "-f", path).CombinedOutput(); err != nil {
		return fmt.Errorf("ssh-keygen: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// PublicKey is the type and base64 of the public half of the key pair at path,
// without the comment; empty when there is no pair. It fails when the public
// half is missing or damaged, or belongs to another key. A private half with a
// passphrase is not compared.
func PublicKey(path string) (string, error) {
	pub := path + ".pub"
	repair := fmt.Sprintf("make it again with ssh-keygen -y -f %s > %s", Word(path), Word(pub))
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Lstat(pub); errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		repair = "its private half is gone too, so restore both from a backup, or delete this file"
	}
	data, err := os.ReadFile(pub)
	if err != nil {
		return "", fmt.Errorf("%w; %s", err, repair)
	}
	key, ok := keyOf(data)
	if !ok {
		return "", fmt.Errorf("%s holds no public key; %s", pub, repair)
	}
	if derived, err := exec.Command("ssh-keygen", "-y", "-P", "", "-f", path).Output(); err == nil {
		if own, _ := keyOf(derived); own != key {
			return "", fmt.Errorf("%s belongs to another key; %s", pub, repair)
		}
	}
	return key, nil
}

// keyOf is the type and base64 of the public key line that text starts with.
func keyOf(text []byte) (key string, ok bool) {
	fields := strings.Fields(string(text))
	if len(fields) < 2 || !holdsKey(fields[0], fields[1]) {
		return "", false
	}
	return fields[0] + " " + fields[1], true
}

// holdsKey says whether text is a whole public key of type kind: the base64 of
// strings with their length before them, the first of which is kind.
func holdsKey(kind, text string) bool {
	blob, err := base64.StdEncoding.DecodeString(text)
	if err != nil || !bytes.HasPrefix(blob, append(binary.BigEndian.AppendUint32(nil, uint32(len(kind))), kind...)) {
		return false
	}
	parts := 0
	for len(blob) >= 4 {
		n := uint64(binary.BigEndian.Uint32(blob)) + 4
		if n > uint64(len(blob)) {
			return false
		}
		blob = blob[n:]
		parts++
	}
	return len(blob) == 0 && parts > 1
}

// configArg is path as one argument of an ssh_config line: in double quotes,
// with \ and " escaped, because ssh reads them as escape and quote, and with
// % doubled, because ssh expands % tokens in IdentityFile.
func configArg(path string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(path) + `"`
}
