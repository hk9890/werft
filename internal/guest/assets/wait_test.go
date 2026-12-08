package assets_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/guest/assets"
)

// waitHost is a sandbox for wait-for-package-manager.sh. Stubs of apt-get,
// systemctl, fuser, snap, sudo and sleep are the whole PATH. apt-daily-upgrade
// runs for unitBusy polls, a lock is held for lockBusy polls after that, and
// the apt timers are active while the file timers-active exists. The
// systemctl stub logs each stop and start; the lock-timeout file goes to the
// sandbox.
type waitHost struct {
	t   *testing.T
	dir string
	// conf is the lock-timeout file the helper writes.
	conf string
}

func newWaitHost(t *testing.T, unitBusy, lockBusy int) *waitHost {
	t.Helper()
	w := &waitHost{t: t, dir: t.TempDir()}
	w.conf = filepath.Join(w.dir, "90setup-lock-timeout")
	bin := filepath.Join(w.dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	w.write("unit-busy", strconv.Itoa(unitBusy))
	w.write("lock-busy", strconv.Itoa(lockBusy))
	w.write("log", "")
	w.write("systemctl-log", "")
	stubs := map[string]string{
		// Decrements the counter and succeeds while it was still positive.
		"busy-while": `n="$(<"$1")"; (( n > 0 )) || exit 1; echo $(( n - 1 )) >"$1"`,
		"systemctl": `case "$1" in
    is-active) [[ -e "$WAIT_TEST/timers-active" ]]; exit ;;
    stop|start) printf '%s\n' "$*" >>"$WAIT_TEST/systemctl-log"; exit 0 ;;
esac
if [[ "${*: -1}" == apt-daily-upgrade.service ]] && busy-while "$WAIT_TEST/unit-busy"; then
    echo activating
else
    echo inactive
fi`,
		"fuser":   `busy-while "$WAIT_TEST/lock-busy"`,
		"snap":    `printf 'snap %s\n' "$*" >>"$WAIT_TEST/log"`,
		"sudo":    `exec "$@"`,
		"sleep":   ``,
		"apt-get": ``,
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The stubs are the whole PATH, so the host's own apt-get cannot answer
	// for a missing one.
	for _, tool := range []string{"bash", "install", "env"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("no %s on this host", tool)
		}
		if err := os.Symlink(path, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *waitHost) write(name, content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *waitHost) read(name string) string {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.dir, name))
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// run sources the helper in a fresh bash with only the stubs on PATH, and
// runs script after it. env adds variables.
func (w *waitHost) run(script string, env ...string) (string, error) {
	w.t.Helper()
	helper := filepath.Join(w.dir, "wait-for-package-manager.sh")
	if err := os.WriteFile(helper, assets.WaitForPackageManager, 0o755); err != nil {
		w.t.Fatal(err)
	}
	c := exec.Command(filepath.Join(w.dir, "bin", "bash"), "-c", `source "$1"`+"\n"+script, "_", helper)
	c.Env = append([]string{"PATH=" + filepath.Join(w.dir, "bin"), "WAIT_TEST=" + w.dir, "APT_LOCK_TIMEOUT_CONF=" + w.conf}, env...)
	out, err := c.CombinedOutput()
	return string(out), err
}

func TestWaitForPackageManagerOnAnIdleMachine(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	out, err := w.run("wait_for_package_manager")
	if err != nil || out != "" {
		t.Fatalf("wait = %v, output %q; want success and no output", err, out)
	}
	if got := w.read("log"); got != "snap wait system seed.loaded" {
		t.Errorf("snap calls = %q, want the wait for the seeding", got)
	}
	info, err := os.Stat(w.conf)
	if err != nil {
		t.Fatalf("no lock-timeout file: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("lock-timeout file mode = %v, want 644, so every user can read it", info.Mode().Perm())
	}
	if data, _ := os.ReadFile(w.conf); string(data) != "DPkg::Lock::Timeout \"600\";\n" {
		t.Errorf("lock-timeout file = %q", data)
	}
}

func TestWaitForPackageManagerWaitsOutABusyJob(t *testing.T) {
	tests := map[string]struct {
		unitBusy, lockBusy int
		counter            string
	}{
		"a running apt-daily-upgrade": {unitBusy: 3, counter: "unit-busy"},
		"a held lock":                 {lockBusy: 2, counter: "lock-busy"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := newWaitHost(t, tt.unitBusy, tt.lockBusy)
			out, err := w.run("wait_for_package_manager")
			if err != nil {
				t.Fatalf("wait = %v\n%s", err, out)
			}
			if w.read(tt.counter) != "0" {
				t.Errorf("%s was not polled until free", tt.counter)
			}
			if tt.unitBusy > 0 && !strings.Contains(out, "unattended-upgrades") {
				t.Errorf("output %q does not say what it waits for", out)
			}
		})
	}
}

func TestWaitForPackageManagerFailsOnAJobThatNeverEnds(t *testing.T) {
	w := newWaitHost(t, 1000, 0)
	out, err := w.run("wait_for_package_manager", "PACKAGE_MANAGER_WAIT_TIMEOUT=30")
	if err == nil || !strings.Contains(out, "systemctl status apt-daily-upgrade") {
		t.Fatalf("wait = %v, output %q; want a failure that names the unit", err, out)
	}
	if w.read("log") != "" {
		t.Error("snap was awaited after a failed wait")
	}
	if _, err := os.Stat(w.conf); !os.IsNotExist(err) {
		t.Errorf("a lock timeout was written after a failed wait: %v", err)
	}
}

func TestWaitForPackageManagerNamesALockTimeoutItCannotWrite(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	missing := filepath.Join(w.dir, "missing-dir", "90setup-lock-timeout")
	out, err := w.run("wait_for_package_manager", "APT_LOCK_TIMEOUT_CONF="+missing)
	if err == nil || !strings.Contains(out, "Could not write the apt lock timeout to "+missing) {
		t.Errorf("wait = %v, output %q; want a failure that names the file", err, out)
	}
}

func TestWaitForPackageManagerPausesTheActiveAptTimers(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	w.write("timers-active", "")
	out, err := w.run(`wait_for_package_manager
printf '%s\n' "$(<"$WAIT_TEST/systemctl-log")"
resume_apt_timers`)
	if err != nil {
		t.Fatalf("wait = %v\n%s", err, out)
	}
	if want := "stop apt-daily.timer\nstop apt-daily-upgrade.timer\n"; out != want {
		t.Errorf("during the wait systemctl got %q, want %q", out, want)
	}
	if got := w.read("systemctl-log"); !strings.HasSuffix(got, "start apt-daily.timer apt-daily-upgrade.timer") {
		t.Errorf("systemctl log = %q, want resume_apt_timers to start both timers", got)
	}
}

func TestResumeAptTimersStartsNoTimerTheWaitDidNotStop(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	if out, err := w.run("wait_for_package_manager && resume_apt_timers"); err != nil {
		t.Fatalf("wait = %v\n%s", err, out)
	}
	if got := w.read("systemctl-log"); got != "" {
		t.Errorf("systemctl log = %q, want nothing for inactive timers", got)
	}
}

func TestWaitForPackageManagerWithoutAptGetDoesNothing(t *testing.T) {
	w := newWaitHost(t, 5, 5)
	w.write("timers-active", "")
	if err := os.Remove(filepath.Join(w.dir, "bin", "apt-get")); err != nil {
		t.Fatal(err)
	}
	if out, err := w.run("wait_for_package_manager"); err != nil {
		t.Fatalf("wait = %v\n%s", err, out)
	}
	if w.read("unit-busy") != "5" || w.read("systemctl-log") != "" {
		t.Error("the wait polled or stopped a timer without apt-get")
	}
	if _, err := os.Stat(w.conf); !os.IsNotExist(err) {
		t.Errorf("a lock timeout was written without apt-get: %v", err)
	}
}
