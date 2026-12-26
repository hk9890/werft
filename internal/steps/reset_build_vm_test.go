package steps_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/recipe"
	"github.com/hk9890/werft/internal/virt"
)

const reverted = "^RevertSnapshot testvm "

// TestBuildVMGoesBackToTheBaseOfTheClone: the build VM is reset only where the
// clone can start from one reset point only, was made, and has a reset point.
func TestBuildVMGoesBackToTheBaseOfTheClone(t *testing.T) {
	reset := func(label, family string) recipe.Step {
		return recipe.Step{Type: "reset", Label: label, Family: family}
	}
	clone, snapshot := recipe.Step{Type: "clone"}, recipe.Step{Type: "snapshot", Label: "clean"}
	tests := []struct {
		name  string
		steps []recipe.Step
		want  []string
	}{
		{"reset and clone", []recipe.Step{reset("base", ""), clone, snapshot}, []string{"base", "base"}},
		{"the last reset before the clone", []recipe.Step{reset("old", ""), reset("base", ""), clone, snapshot}, []string{"old", "base", "base"}},
		{"no clone", []recipe.Step{reset("base", ""), {Type: "snapshot", Label: "mine"}}, []string{"base"}},
		{"no reset", []recipe.Step{clone, snapshot}, nil},
		{"a reset that can be skipped", []recipe.Step{reset("base", "ubuntu"), clone, snapshot}, nil},
		{"two resets that can be the last", []recipe.Step{reset("old", ""), reset("base", "ubuntu"), clone, snapshot}, []string{"old"}},
		{"a skipped clone", []recipe.Step{reset("base", ""), {Type: "clone", Family: "omarchy"}}, []string{"base"}},
		{"a clone without a reset point", []recipe.Step{reset("base", ""), clone}, []string{"base"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			for _, label := range []string{"old", "base"} {
				must(t, w.fake.CreateSnapshot(vm, label, ""))
			}
			if _, err := w.provision(&recipe.Recipe{Steps: tt.steps}, true); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range w.entries() {
				if label, ok := strings.CutPrefix(e, "RevertSnapshot testvm "); ok {
					got = append(got, label)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("the build VM was reset to %q, want %q", got, tt.want)
			}
		})
	}
}

// TestFailedCleanupKeepsTheBuildVM: a recipe without the undo of sudo-grant
// fails at its end, after the clone has its reset point.
func TestFailedCleanupKeepsTheBuildVM(t *testing.T) {
	w := newWorld(t)
	rec := setupRecipe(t)
	rec.Steps = slices.DeleteFunc(rec.Steps, func(s recipe.Step) bool { return s.Type == "undo" && s.Undo == "sudo-grant" })
	if _, err := w.provision(rec, true); err == nil {
		t.Fatal("provision passed without the undo of sudo-grant")
	}
	if w.index("^CreateSnapshot testvm-full clean$") < 0 {
		t.Fatal("the run failed before the reset point of the clone")
	}
	if n := w.count(reverted); n != 1 {
		t.Errorf("the build VM was reset %d times, want only the reset step of the recipe", n)
	}
}

func TestFailedProvisionKeepsTheBuildVM(t *testing.T) {
	w := newWorld(t)
	w.fake.FailOn("CreateSnapshot testvm-full clean", failure.New(failure.Failed, "disk full"))
	if _, err := provision(t, w, true); err == nil {
		t.Fatal("provision passed")
	}
	if n := w.count(reverted); n != 1 {
		t.Errorf("the build VM was reset %d times, want only the reset step of the recipe", n)
	}
}

// TestFailedResetOfTheBuildVMIsAWarning: the clone holds the result, so the
// run succeeds. A build VM that someone started meanwhile keeps running.
func TestFailedResetOfTheBuildVMIsAWarning(t *testing.T) {
	w := newWorld(t)
	w.shell.onRun = func(cmd string) {
		if strings.Contains(cmd, "systemd-id128 new") {
			must(t, w.fake.StartDomain(vm))
		}
	}
	r, err := provision(t, w, true)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if r.Domain != "testvm-full" || !strings.Contains(w.out.String(), "warning: testvm is not reset") {
		t.Errorf("the run ends on %s without the warning:\n%s", r.Domain, w.out.String())
	}
	if s, _ := w.fake.DomainState(vm); s != virt.StateRunning || w.count(reverted) != 1 {
		t.Errorf("testvm is %s and was reset %d times; want it running and one reset", s, w.count(reverted))
	}
}

// TestProvisionKeepsWorkInTheBuildVM: a build VM that ran since the clone, and
// is off again, can hold work that no clone has.
func TestProvisionKeepsWorkInTheBuildVM(t *testing.T) {
	w := newWorld(t)
	w.shell.onRun = func(cmd string) {
		if strings.Contains(cmd, "systemd-id128 new") {
			must(t, w.fake.StartDomain(vm))
			must(t, w.fake.DestroyDomain(vm))
		}
	}
	if _, err := provision(t, w, true); err != nil {
		t.Fatalf("provision: %v", err)
	}
	if n := w.count(reverted); n != 1 || !strings.Contains(w.out.String(), "warning: testvm is not reset") {
		t.Errorf("the build VM was reset %d times, output:\n%s", n, w.out.String())
	}
}

// TestProvisionRefusesLeftoverVolumesFirst: a half-done removal of testvm-full
// leaves a volume without a VM, and the copy would fail on its name.
func TestProvisionRefusesLeftoverVolumesFirst(t *testing.T) {
	w := newWorld(t)
	w.defineClone()
	must(t, w.fake.UndefineDomain("testvm-full", virt.UndefineKeepNVRAM))
	must(t, w.fake.DeleteVolume("default", "testvm-full.qcow2"))
	_, err := provision(t, w, true)
	if !failure.Is(err, failure.Conflict) || !strings.Contains(err.Error(), "vol-delete --pool nvram testvm-full_VARS.qcow2") {
		t.Fatalf("err = %v, want a conflict that names the volume", err)
	}
	if n := w.count(reverted); n != 0 {
		t.Error("provision reset the build VM")
	}
}
