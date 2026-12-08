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
// runs for unitBusy polls, and a lock is held for lockBusy polls after that.
// The file timer-<name> holds what systemctl is-enabled says for a timer;
// mask and unmask change it, and the systemctl stub logs each mask, unmask
// and start. The lock-timeout file goes to the sandbox.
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
	w.write("timer-apt-daily.timer", "enabled")
	w.write("timer-apt-daily-upgrade.timer", "enabled")
	stubs := map[string]string{
		// Decrements the counter and succeeds while it was still positive.
		"busy-while": `n="$(<"$1")"; (( n > 0 )) || exit 1; echo $(( n - 1 )) >"$1"`,
		"systemctl": `case "$1" in
    is-enabled) printf '%s\n' "$(<"$WAIT_TEST/timer-$2")"; exit ;;
    mask)
        printf '%s\n' "$*" >>"$WAIT_TEST/systemctl-log"
        for t in "${@:4}"; do
            printf '%s\n' "$(<"$WAIT_TEST/timer-$t")" >"$WAIT_TEST/unmasked-$t"
            echo masked-runtime >"$WAIT_TEST/timer-$t"
        done
        exit 0 ;;
    unmask)
        printf '%s\n' "$*" >>"$WAIT_TEST/systemctl-log"
        printf '%s\n' "$(<"$WAIT_TEST/unmasked-$3")" >"$WAIT_TEST/timer-$3"
        exit 0 ;;
    start)
        printf '%s\n' "$*" >>"$WAIT_TEST/systemctl-log"
        [[ ! -e "$WAIT_TEST/start-fails" ]]; exit ;;
esac
if [[ "${*: -1}" == apt-daily-upgrade.service ]] && busy-while "$WAIT_TEST/unit-busy"; then
    echo activating
else
    echo inactive
fi`,
		"fuser":   `busy-while "$WAIT_TEST/lock-busy"`,
		"snap":    `printf 'snap %s\n' "$*" >>"$WAIT_TEST/log"`,
		"sudo":    `[[ "$1" == -n ]] && shift; exec "$@"`,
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
	for _, tool := range []string{"bash", "sh", "cat", "chmod", "env"} {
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
	if content != "" {
		content += "\n"
	}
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

func (w *waitHost) confMode() os.FileMode {
	w.t.Helper()
	info, err := os.Stat(w.conf)
	if err != nil {
		w.t.Fatalf("no lock-timeout file: %v", err)
	}
	return info.Mode().Perm()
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
	if mode := w.confMode(); mode != 0o644 {
		t.Errorf("lock-timeout file mode = %v, want 644, so every user can read it", mode)
	}
	if data, _ := os.ReadFile(w.conf); string(data) != "DPkg::Lock::Timeout \"600\";\n" {
		t.Errorf("lock-timeout file = %q", data)
	}
}

func TestWaitForPackageManagerRewritesTheLockTimeout(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	if out, err := w.run("wait_for_package_manager"); err != nil {
		t.Fatalf("first wait = %v\n%s", err, out)
	}
	if err := os.Chmod(w.conf, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := w.run("wait_for_package_manager"); err != nil {
		t.Fatalf("second wait = %v\n%s", err, out)
	}
	if mode := w.confMode(); mode != 0o644 {
		t.Errorf("lock-timeout file mode after a second run = %v, want 644 again", mode)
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

func TestWaitForPackageManagerMasksTheAptTimersUntilResume(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	out, err := w.run(`wait_for_package_manager
printf '%s\n' "$(<"$WAIT_TEST/systemctl-log")"
resume_apt_timers`)
	if err != nil {
		t.Fatalf("wait and resume = %v\n%s", err, out)
	}
	if want := "mask --runtime --now apt-daily.timer apt-daily-upgrade.timer\n"; out != want {
		t.Errorf("during the wait systemctl got %q, want %q", out, want)
	}
	want := strings.Join([]string{
		"mask --runtime --now apt-daily.timer apt-daily-upgrade.timer",
		"unmask --runtime apt-daily.timer",
		"start apt-daily.timer",
		"unmask --runtime apt-daily-upgrade.timer",
		"start apt-daily-upgrade.timer",
	}, "\n")
	if got := w.read("systemctl-log"); got != want {
		t.Errorf("systemctl log =\n%s\nwant\n%s", got, want)
	}
}

func TestResumeAptTimersStartsNoTimerTheUserDisabled(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	w.write("timer-apt-daily-upgrade.timer", "disabled")
	if out, err := w.run("wait_for_package_manager && resume_apt_timers"); err != nil {
		t.Fatalf("wait and resume = %v\n%s", err, out)
	}
	if strings.Contains(w.read("systemctl-log"), "start apt-daily-upgrade.timer") {
		t.Error("resume started a timer the user disabled")
	}
	if got := w.read("timer-apt-daily-upgrade.timer"); got != "disabled" {
		t.Errorf("apt-daily-upgrade.timer is %q after resume, want disabled again", got)
	}
}

func TestResumeAptTimersUndoesTheMaskOfAKilledRun(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	w.write("timer-apt-daily.timer", "masked-runtime")
	w.write("unmasked-apt-daily.timer", "enabled")
	if out, err := w.run("resume_apt_timers"); err != nil {
		t.Fatalf("resume = %v\n%s", err, out)
	}
	log := w.read("systemctl-log")
	if !strings.Contains(log, "start apt-daily.timer") {
		t.Errorf("systemctl log = %q, want the masked timer started", log)
	}
	if strings.Contains(log, "apt-daily-upgrade.timer") {
		t.Errorf("systemctl log = %q, want the unmasked timer left alone", log)
	}
}

func TestResumeAptTimersWarnsOnAFailedStart(t *testing.T) {
	w := newWaitHost(t, 0, 0)
	w.write("start-fails", "")
	out, err := w.run("wait_for_package_manager && resume_apt_timers")
	if err != nil {
		t.Errorf("wait and resume = %v, want success: a failed restart must not fail the run", err)
	}
	if !strings.Contains(out, "run: sudo systemctl start apt-daily.timer") {
		t.Errorf("output %q does not say how to start the timer", out)
	}
}

func TestWaitForPackageManagerWithoutAptGetDoesNothing(t *testing.T) {
	w := newWaitHost(t, 5, 5)
	if err := os.Remove(filepath.Join(w.dir, "bin", "apt-get")); err != nil {
		t.Fatal(err)
	}
	if out, err := w.run("wait_for_package_manager"); err != nil {
		t.Fatalf("wait = %v\n%s", err, out)
	}
	if w.read("unit-busy") != "5" || w.read("systemctl-log") != "" {
		t.Error("the wait polled or masked a timer without apt-get")
	}
	if _, err := os.Stat(w.conf); !os.IsNotExist(err) {
		t.Errorf("a lock timeout was written without apt-get: %v", err)
	}
}
