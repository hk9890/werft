package steps_test

import (
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/steps"
)

// reached is a run on the running build VM whose guest answered SSH.
func (w *world) reached() *pipeline.Run {
	must(w.t, w.fake.StartDomain(vm))
	r := w.newRun(true)
	if !r.Reach("true") {
		w.t.Fatal("the guest does not answer")
	}
	return r
}

// With no config.toml, the built-in probe detects an Ubuntu guest.
func TestDetectUbuntuWithoutConfig(t *testing.T) {
	w := newWorld(t)
	r := w.reached()
	r.Families = config.Default().Families
	must(t, steps.DetectGuest{}.Run(r))
	if r.Family != "ubuntu" {
		t.Errorf("family = %q, want ubuntu", r.Family)
	}
}

// A guest that matches no probe gets no family, and the steps with a family
// key skip.
func TestUnknownGuestSkipsFamilySteps(t *testing.T) {
	w := newWorld(t)
	w.shell.osID = "debian"
	must(t, w.fake.StartDomain(vm))
	r, err := w.run([]pipeline.Entry{
		{Name: "wait-ssh", Step: steps.WaitSSH{}},
		{Name: "detect-guest", Step: steps.DetectGuest{}},
		{Name: "run", Family: "ubuntu", Step: steps.Run{Command: "ubuntu-only"}},
		{Name: "run", Step: steps.Run{Command: "every-guest"}},
	}, true)
	must(t, err)
	if r.Family != "" {
		t.Errorf("family = %q, want none", r.Family)
	}
	if w.index("ubuntu-only") >= 0 || w.index("every-guest") < 0 {
		t.Errorf("commands = %q, want only the step without a family", w.entries())
	}
	if !strings.Contains(w.out.String(), "testvm matches no guest family") {
		t.Errorf("output = %q", w.out.String())
	}
}

// A guest that matches two probes fails detect-guest with usage.
func TestDetectTwoFamiliesFails(t *testing.T) {
	w := newWorld(t)
	r := w.reached()
	r.Families["debian"] = config.Family{Detect: "grep -qx 'ID=ubuntu' /etc/os-release"}
	err := steps.DetectGuest{}.Run(r)
	if !failure.Is(err, failure.Usage) || !strings.Contains(err.Error(), "debian and ubuntu") {
		t.Errorf("DetectGuest = %v, want usage naming both families", err)
	}
}

// Autologin and wait-session on a guest of no family fail with unsupported
// and name config.toml; prepare skips the GDM check there.
func TestDesktopStepsOfNoFamily(t *testing.T) {
	w := newWorld(t)
	r := w.reached()
	before := len(w.entries())
	for name, step := range map[string]pipeline.Step{"autologin": &steps.Autologin{}, "wait-session": steps.WaitSession{}} {
		err := step.Run(r)
		if !failure.Is(err, failure.Unsupported) || !strings.Contains(err.Error(), "add [families.<name>] to config.toml") {
			t.Errorf("%s = %v, want unsupported", name, err)
		}
	}
	must(t, (&steps.Autologin{Prepare: true}).Run(r))
	if got := w.entries()[before:]; len(got) != 0 {
		t.Errorf("the steps ran %q in a guest of no family", got)
	}
}

// A family without autologin logs in by itself: autologin writes nothing
// and has nothing to clean up. A family without a session fails
// wait-session.
func TestFamilyWithoutAutologinOrSession(t *testing.T) {
	w := newWorld(t)
	r := w.reached()
	r.Families["server"] = config.Family{Detect: "[ -f /etc/server ]"}
	r.Family = "server"
	before := len(w.entries())
	a := &steps.Autologin{}
	must(t, a.Run(r))
	must(t, a.Cleanup(r))
	must(t, (&steps.Autologin{Prepare: true}).Run(r))
	if got := w.entries()[before:]; len(got) != 0 {
		t.Errorf("autologin ran %q in a family without autologin", got)
	}
	err := steps.WaitSession{}.Run(r)
	if !failure.Is(err, failure.Unsupported) || !strings.Contains(err.Error(), `the family "server" of testvm names no desktop session`) {
		t.Errorf("wait-session = %v, want unsupported", err)
	}
}
