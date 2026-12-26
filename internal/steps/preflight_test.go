package steps_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/steps"
)

// TestHostFilesAreCheckedBeforeTheReset: a host file that cannot be copied
// costs no reset and no boot.
func TestHostFilesAreCheckedBeforeTheReset(t *testing.T) {
	dir := t.TempDir()
	put := func(name string) string {
		path := filepath.Join(dir, name)
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte("true\n"), 0o600))
		return path
	}
	link := func(name string) string {
		path := filepath.Join(dir, name)
		must(t, os.Symlink(put("target.sh"), path))
		return path
	}
	put("linked/run.sh")
	link("linked/helper.sh")
	put("good/run.sh")
	must(t, os.Mkdir(filepath.Join(dir, "good", "sub"), 0o700))
	tests := []struct {
		name string
		step pipeline.Step
		want string
	}{
		{"upload of a symlink", steps.Upload{Files: []string{link("link.sh")}}, "link.sh is no regular file"},
		{"upload of a missing file", steps.Upload{Files: []string{filepath.Join(dir, "none.sh")}}, "none.sh"},
		{"checks with a symlink", steps.Checks{Dir: filepath.Join(dir, "linked")}, "helper.sh is no regular file"},
		{"checks without the script", steps.Checks{Dir: filepath.Join(dir, "good"), Command: "none.sh"}, "none.sh"},
		{"checks whose script is a directory", steps.Checks{Dir: filepath.Join(dir, "good"), Command: "sub"}, "is a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			_, err := w.run([]pipeline.Entry{{Name: "reset", Step: steps.Reset{}}, {Name: "boot", Step: steps.Boot{}}, {Name: "files", Step: tt.step}}, true)
			if !failure.Is(err, failure.Usage) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want usage with %q", err, tt.want)
			}
			if i := w.index("^(RevertSnapshot|StartDomain|DestroyDomain)"); i >= 0 {
				t.Errorf("the run got as far as %q", w.entries()[i])
			}
		})
	}
	w := newWorld(t)
	if _, err := w.run([]pipeline.Entry{{Name: "boot", Step: steps.Boot{}}, {Name: "wait-ssh", Step: steps.WaitSSH{}}, {Name: "checks", Step: steps.Checks{Dir: filepath.Join(dir, "good")}}}, true); err != nil {
		t.Errorf("control: checks with run.sh: %v", err)
	}
}

func TestPrepareReadsTheKeysBeforeTheBoot(t *testing.T) {
	for _, name := range []string{"werft", "user"} {
		w := freshWorld(t)
		path := w.key + ".pub"
		if name == "user" {
			path = w.userKey + ".pub"
		}
		must(t, os.Remove(path))
		must(t, os.Mkdir(path, 0o700))
		if _, err := w.run(steps.Prepare(), true); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s key: err = %v, want the unreadable %s", name, err, path)
		}
		if w.index("^StartDomain") >= 0 {
			t.Errorf("%s key: prepare started the VM", name)
		}
	}
}

func TestPrepareFailsWhenTheGuestKeepsRefusingTheWerftKey(t *testing.T) {
	w := freshWorld(t)
	w.shell.refusesWerftKey = true
	if _, err := w.run(steps.Prepare(), true); err == nil || !strings.Contains(err.Error(), "testvm still rejects the werft key") {
		t.Errorf("err = %v", err)
	}
	if w.index("^CreateSnapshot") >= 0 {
		t.Error("prepare took the reset point of a guest that refuses the werft key")
	}
}

func TestKeyringHelperThatNamesNoKeyring(t *testing.T) {
	w := newWorld(t)
	w.shell.keyring = "/org/freedesktop/secrets/collection/a b; reboot"
	_, err := provision(t, w, true)
	if err == nil || !strings.Contains(err.Error(), "named no keyring") {
		t.Fatalf("err = %v", err)
	}
	if w.index("b; reboot") >= 0 {
		t.Error("the text of the helper reached a guest command")
	}
}

// TestRefusedKeyDoesNotBlameTheDisk: an sshd that refuses the werft key runs,
// so the disk is open.
func TestRefusedKeyDoesNotBlameTheDisk(t *testing.T) {
	w := newWorld(t)
	w.omarchy()
	w.shell.keyRejected = true
	_, err := provision(t, w, true)
	if !failure.Is(err, failure.Timeout) || !strings.Contains(err.Error(), "the last ssh try said: tester@host: Permission denied") {
		t.Fatalf("err = %v, want a timeout with the ssh line", err)
	}
	if strings.Contains(err.Error(), "disk password") {
		t.Errorf("err = %v blames the disk password", err)
	}
}
