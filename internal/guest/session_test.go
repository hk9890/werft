package guest_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/guest"
)

// inSession runs cmd as sshd does, on a host whose systemd user manager holds
// environment, and gives its output and exit status.
func inSession(t *testing.T, environment, cmd, stdin string) (string, int) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\ncat <<'EOF'\n" + environment + "\nEOF\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", cmd)
	c.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "SHELL=/bin/sh", "XDG_RUNTIME_DIR=/run/user/7", "HOME=" + bin}
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(out), c.ProcessState.ExitCode()
}

const desktop = "HOME=/elsewhere\nWAYLAND_DISPLAY=wayland-0\nDISPLAY=:0\nXAUTHORITY=$'/a b'\nEDITOR=vi"

// TestSessionCommand: the command gets the display variables of the session
// and no other of its variables, its quotes stay, and stdin is its own.
func TestSessionCommand(t *testing.T) {
	out, code := inSession(t, desktop, guest.SessionCommand(`echo "$WAYLAND_DISPLAY $DISPLAY [$EDITOR] [$XAUTHORITY] $DBUS_SESSION_BUS_ADDRESS" 'it'"'"'s'; cat; exit 3`), "input")
	if want := "wayland-0 :0 [] [] unix:path=/run/user/7/bus it's\ninput"; out != want || code != 3 {
		t.Errorf("command = %q, exit %d; want %q, exit 3", out, code, want)
	}
	if out, code := inSession(t, "EDITOR=vi", guest.SessionCommand("echo [$DISPLAY]"), ""); out != "[]\n" || code != 0 {
		t.Errorf("command without a session = %q, exit %d; want it to run", out, code)
	}
}

// TestSessionCommandKeeps255ForSSH: ssh exits 255 for its own errors, and for
// a command that a signal killed.
func TestSessionCommandKeeps255ForSSH(t *testing.T) {
	for cmd, want := range map[string]int{"exit 255": 254, "exit 254": 254, "kill -SEGV $$": 139, "true": 0} {
		if out, code := inSession(t, desktop, guest.SessionCommand(cmd), ""); code != want {
			t.Errorf("%q exits %d (%q), want %d", cmd, code, out, want)
		}
	}
}

func TestSessionArgv(t *testing.T) {
	if out, code := inSession(t, desktop, guest.SessionArgv("printf", "%s|", "a b", "$x"), ""); out != "a b|$x|" || code != 0 {
		t.Errorf("argv = %q, exit %d", out, code)
	}
	if out, code := inSession(t, "EDITOR=vi", guest.SessionArgv("echo", "ran"), ""); out != "" || code != guest.NoSession {
		t.Errorf("argv without a session = %q, exit %d; want exit %d and no run", out, code, guest.NoSession)
	}
}
