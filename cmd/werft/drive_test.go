package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/lease"
	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
)

func TestDriveArguments(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	lh := newLifecycleHost(t)
	before := len(lh.fake.Calls())
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "abc123"}, "one command in quotes"},
		{[]string{"run", "abc123", "ls", "-l"}, "one command in quotes"},
		{[]string{"type", "abc123", "hello", "world"}, "one text in quotes"},
		{[]string{"key", "abc123"}, "key combinations"},
		{[]string{"reboot"}, "one lease id"},
		{[]string{"screenshot", "abc123", "shot.png"}, "one lease id"},
		{[]string{"screenshot", "abc123", "--region", "10x10"}, "--region is"},
		{[]string{"screenshot", "abc123", "--region", "10x10+0+0x"}, "--region is"},
		{[]string{"screenshot", "abc123", "--region", "0x10+0+0"}, "--region is"},
		{[]string{"click", "abc123", "5"}, "x and y"},
		{[]string{"click", "abc123", "5", "y"}, "whole numbers"},
		{[]string{"click", "abc123", "5", "5", "--button", "side"}, "--button is"},
		{[]string{"click", "--count", "0", "abc123", "5", "5"}, "--count is"},
	} {
		if r := lh.run(append([]string{"--json"}, tt.args...)...); r.code != 2 || !strings.Contains(r.stdout, tt.want) {
			t.Errorf("werft %q = %+v, want exit 2 with %q", tt.args, r, tt.want)
		}
	}
	if calls := lh.fake.Calls()[before:]; len(calls) > 0 {
		t.Errorf("a refused command called libvirt: %v", calls)
	}
}

// TestDriveRefusesWhatIsNoLease: the commands that use a VM act on a lease
// id alone, so no name of a build VM reaches one.
func TestDriveRefusesWhatIsNoLease(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	lh := newLifecycleHost(t)
	lh.fake.SetState("vm1", virt.StateRunning)
	for _, args := range [][]string{{"run", "ID", "true"}, {"screenshot", "ID"}, {"click", "ID", "1", "1"}, {"key", "ID", "enter"}, {"type", "ID", "x"}, {"reboot", "ID"}} {
		for id, code := range map[string]int{"vm1": 2, "zzzzzz": 3} {
			call := slices.Clone(args)
			call[1] = id
			if r := lh.run(call...); r.code != code {
				t.Errorf("werft %q = %+v, want exit %d", call, r, code)
			}
		}
	}
	if keys, events := lh.fake.SentKeys("vm1"), lh.fake.PointerEvents("vm1"); len(keys)+len(events) != 0 {
		t.Errorf("vm1 got the keys %v and the pointer events %q", keys, events)
	}
}

func TestScreenshotPrintsThePath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	lh := newLifecycleHost(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	name := addLease(t, lh, "abc123", clock())
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	img.Set(5, 5, color.White)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	lh.fake.SetScreenshot(name, "image/png", buf.Bytes())

	r := lh.run("--json", "screenshot", "abc123", "--region", "10x10+0+0")
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &doc); r.code != 0 || err != nil {
		t.Fatalf("screenshot = %+v, %v", r, err)
	}
	path, _ := doc["path"].(string)
	if _, err := os.Stat(path); err != nil || filepath.Base(filepath.Dir(path)) != "abc123" || doc["width"] != 40.0 || doc["height"] != 30.0 || doc["dark"] != false {
		t.Errorf("screenshot = %v, %v; want a file in the lease directory and the size of the screen", doc, err)
	}
	if r := lh.run("screenshot", "abc123"); r.code != 0 || !strings.HasSuffix(r.stdout, ".png\n") || strings.Count(r.stdout, "\n") != 1 {
		t.Errorf("screenshot text = %+v, want the path alone", r)
	}
}

func TestKeyPressesNamedKeys(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	lh := newLifecycleHost(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	name := addLease(t, lh, "abc123", clock())
	if r := lh.run("--json", "key", "abc123", "alt+tab", "enter"); r.code != 0 || strings.Join(strings.Fields(r.stdout), "") != `{"id":"abc123"}` {
		t.Errorf("key = %+v", r)
	}
	if got := lh.fake.SentKeys(name); !slices.EqualFunc(got, [][]uint32{{56, 15}, {28}}, slices.Equal[[]uint32]) {
		t.Errorf("keys = %v", got)
	}
}

// fakeSSH puts an ssh in PATH that stands for the guest: body handles the
// remote command in $last, and what it does not handle runs on this host.
func fakeSSH(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nfor last; do :; done\ncase $last in\n" + body + "\nesac\nexec sh -c \"$last\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
}

func TestClickPassesItsArguments(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	lh := newLifecycleHost(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	name := addLease(t, lh, "abc123", clock())
	text, err := lh.fake.DomainXML(name, true)
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := lh.fake.DomainMetadata(name, lease.Namespace)
	if err := lh.fake.DestroyDomain(name); err != nil {
		t.Fatal(err)
	}
	if err := lh.fake.UndefineDomain(name, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := lh.fake.DefineDomain(strings.Replace(text, "</devices>", "<input type='tablet' bus='usb'/></devices>", 1)); err != nil {
		t.Fatal(err)
	}
	if got, _ := lh.fake.DomainMetadata(name, lease.Namespace); got == "" {
		if err := lh.fake.SetDomainMetadata(name, lease.Namespace, "werft", meta); err != nil {
			t.Fatal(err)
		}
	}
	lh.fake.SetState(name, virt.StateRunning)
	// The screen is dark: click does not care, and screenshot warns.
	lh.fake.SetScreenshot(name, "image/png", darkPNG(t, 200, 100))
	if r := lh.run("click", "abc123", "50", "10", "--button", "right", "--count", "2"); r.code != 0 || r.stdout != "" {
		t.Errorf("click = %+v", r)
	}
	want := []string{"move 8273 3440", "right true", "right false", "right true", "right false"}
	if got := lh.fake.PointerEvents(name); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	if r := lh.run("--json", "screenshot", "abc123"); r.code != 0 || !strings.Contains(r.stderr, "shows no picture") || !strings.Contains(r.stdout, `"dark": true`) {
		t.Errorf("screenshot of a dark screen = %+v, want a warning", r)
	}
}

func darkPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTypePassesTheText(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fakeSSH(t, "*gjs*) printf '97 38,0,0 |\\n98 56,0,0 |\\n'; exit 0;;")
	lh := newLifecycleHost(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	name := addLease(t, lh, "abc123", clock())
	if r := lh.run("type", "abc123", "ab a"); r.code != 0 {
		t.Errorf("type = %+v", r)
	}
	if got := lh.fake.SentKeys(name); !slices.EqualFunc(got, [][]uint32{{30}, {48}, {57}, {30}}, slices.Equal[[]uint32]) {
		t.Errorf("keys = %v", got)
	}
}

// TestRebootCommand: a plain reboot asks what blocks the shutdown, --force does
// not, and a desktop session that ran before has to come back.
func TestRebootCommand(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	log := filepath.Join(t.TempDir(), "log")
	fakeSSH(t, "*ListInhibitors*) echo asked >>"+log+"; echo '{\"data\":[[]]}'; exit 0;;\n*poweroff*) echo off >>"+log+"; exit 255;;\n*pgrep*) echo session >>"+log+"; exit 0;;\n*) exit 0;;")
	lh := newLifecycleHost(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	name := addLease(t, lh, "abc123", clock())
	dir, err := state.Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir.Images(), []byte("[[image]]\nname = \"vm-plain-20261102\"\nimage = \"vm\"\ntier = \"plain\"\nfamily = \"ubuntu\"\nsystemd = 255\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--json", "reboot", "abc123"}, "session\nasked\noff\n"},
		{[]string{"--json", "reboot", "abc123", "--force"}, "session\noff\n"},
	} {
		_ = os.Remove(log)
		lh.fake.SetState(name, virt.StateRunning)
		r := lh.run(tt.args...)
		// The fake domain stays on, so the reboot ends at the wait for it.
		got, _ := os.ReadFile(log)
		if string(got) != tt.want || r.code != 7 || !strings.Contains(r.stdout, "did not shut down") {
			t.Errorf("werft %q ran %q and gave %+v, want %q and a timeout", tt.args, got, r, tt.want)
		}
	}
}

// TestRun: the exit code, the streams and the document of werft run.
func TestRun(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	fakeSSH(t, "*drop*) echo some; echo closed >&2; exit 255;;")
	lh := newLifecycleHost(t)
	setClock(t, time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC))
	addLease(t, lh, "abc123", clock())

	if r := lh.run("run", "abc123", "echo out; echo err >&2"); r.code != 0 || r.stdout != "out\n" || r.stderr != "err\n" {
		t.Errorf("run = %+v", r)
	}
	if r := lh.run("run", "abc123", "echo out; exit 3"); r.code != 11 || r.stdout != "out\n" || r.stderr != "werft: the command in lease abc123 exited with status 3\n" {
		t.Errorf("run of a failing command = %+v, want exit 11", r)
	}
	r := lh.run("--json", "run", "abc123", "echo out; echo err >&2; exit 3")
	var doc ranJSON
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil || r.code != 11 || r.stderr != "" {
		t.Fatalf("run --json = %+v, %v; want one document", r, err)
	}
	if doc.ExitCode == nil || *doc.ExitCode != 3 || doc.Stdout != "out\n" || doc.Stderr != "err\n" || doc.Error["kind"] != "command_failed" {
		t.Errorf("document = %+v", doc)
	}
	if r := lh.run("--json", "run", "abc123", "true"); r.code != 0 || strings.Contains(r.stdout, "error") || !strings.Contains(r.stdout, `"exit_code": 0`) {
		t.Errorf("run --json of true = %+v", r)
	}
	if r := lh.run("--json", "run", "abc123", "drop"); r.code != 1 || !strings.Contains(r.stdout, "may or may not have run") || !strings.Contains(r.stdout, `"exit_code": null`) || !strings.Contains(r.stdout, "some") || !strings.Contains(r.stdout, "closed") {
		t.Errorf("run over a dropped connection = %+v, want failed with the output so far", r)
	}
}
