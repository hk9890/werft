package steps_test

import (
	"strings"
	"testing"

	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/recipe"
	"github.com/hk9890/werft/internal/steps"
	"github.com/hk9890/werft/internal/virt"
)

const reverted = "^RevertSnapshot testvm "

func recipeOf(s ...recipe.Step) []pipeline.Entry {
	return steps.FromRecipe(&recipe.Recipe{Steps: s})
}

// TestFromRecipeResetsTheBuildVMLast: the build VM goes back to a reset point
// only where the clone can start from no other state.
func TestFromRecipeResetsTheBuildVMLast(t *testing.T) {
	reset := func(label, family string) recipe.Step {
		return recipe.Step{Type: "reset", Label: label, Family: family}
	}
	clone, snapshot := recipe.Step{Type: "clone"}, recipe.Step{Type: "snapshot", Label: "clean"}
	tests := []struct {
		name  string
		steps []recipe.Step
		want  string
	}{
		{"reset and clone", []recipe.Step{reset("base", ""), clone, snapshot}, "base"},
		{"the last reset before the clone", []recipe.Step{reset("old", ""), reset("base", ""), clone, snapshot}, "base"},
		{"no clone", []recipe.Step{reset("base", ""), snapshot}, ""},
		{"no reset", []recipe.Step{clone, snapshot}, ""},
		{"a reset that can be skipped", []recipe.Step{reset("base", "ubuntu"), clone, snapshot}, ""},
		{"two resets that can be the last", []recipe.Step{reset("old", ""), reset("base", "ubuntu"), clone, snapshot}, ""},
		{"a reset and a clone of one family", []recipe.Step{reset("base", "ubuntu"), {Type: "clone", Family: "ubuntu"}, snapshot}, "base"},
		{"a reset after the clone", []recipe.Step{clone, reset("base", ""), snapshot}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := recipeOf(tt.steps...)
			last, ok := entries[len(entries)-1].Step.(steps.ResetBuildVM)
			if ok != (tt.want != "") || last.Label != tt.want {
				t.Errorf("last step = %#v, want a reset of the build VM to %q", entries[len(entries)-1].Step, tt.want)
			}
		})
	}
}

// TestBuildVMKeepsAStateThatNoCloneHolds: the state of the build VM is the
// only copy of the result when the clone step was skipped, and the clone is
// not finished without its reset point.
func TestBuildVMKeepsAStateThatNoCloneHolds(t *testing.T) {
	reset := recipe.Step{Type: "reset", Label: "provision-base"}
	tests := map[string][]recipe.Step{
		"the clone step is skipped": {reset, {Type: "clone", Family: "omarchy"}},
		"no reset point":            {reset, {Type: "clone"}},
	}
	for name, s := range tests {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if _, err := w.run(recipeOf(s...), true); err != nil {
				t.Fatal(err)
			}
			if n := w.count(reverted); n != 1 {
				t.Errorf("the build VM was reset %d times, want only the reset step of the recipe", n)
			}
		})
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
