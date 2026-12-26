package steps

import (
	"slices"

	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/recipe"
)

// FromRecipe turns the steps of a recipe into pipeline entries. After a clone
// that can start from one reset point only, the build VM goes back to it. Where
// the clone can start from no reset, or from more than one reset point, the
// build VM keeps its state.
func FromRecipe(rec *recipe.Recipe) []pipeline.Entry {
	var out []pipeline.Entry
	cloned := false
	var bases []string
	for i, s := range rec.Steps {
		e := pipeline.Entry{Name: s.Type, ID: s.ID, Family: s.Family}
		switch s.Type {
		case "reset":
			e.Step = Reset{Label: s.Label}
		case "boot":
			e.Step = Boot{}
		case "viewer":
			e.Step = Viewer{}
		case "wait-ssh":
			e.Step = WaitSSH{}
		case "verify-guest-password":
			e.Step = VerifyGuestPassword{}
		case "detect-guest":
			e.Step = DetectGuest{}
		case "hostname":
			e.Step = Hostname{}
		case "luks-mark":
			e.Step = LUKSMark{}
		case "autologin":
			e.Step = &Autologin{}
		case "upload":
			e.Step = Upload{Files: s.Files}
		case "wait-session":
			e.Step = WaitSession{}
		case "unlock-keyring":
			e.Step = UnlockKeyring{}
		case "sudo-grant":
			e.Step = &SudoGrant{}
		case "usb-passthrough":
			e.Step = &UsbPassthrough{Label: s.Label}
		case "pinentry":
			e.Step = &Pinentry{Secret: s.Secret, Spec: rec.Secrets[s.Secret]}
		case "run":
			e.Step = Run{Command: s.Command, Secret: s.Secret, Spec: rec.Secrets[s.Secret]}
		case "checks":
			e.Step = Checks{Dir: s.Dir, Command: s.Command}
		case "reboot":
			e.Step = Reboot{}
		case "poweroff":
			e.Step = Poweroff{}
		case "clone":
			bases = basesOf(rec.Steps[:i], s.Family)
			e.Step = Clone{Bases: bases}
			cloned = true
		case "generalize":
			e.Step = Generalize{}
		case "snapshot":
			e.Step = &Snapshot{Label: s.Label, OnClone: cloned}
		case "undo":
			e.Step = pipeline.Undo{ID: s.Undo}
		}
		out = append(out, e)
	}
	if len(bases) == 1 && bases[0] != "" {
		out = append(out, pipeline.Entry{Name: "reset-build-vm", Step: ResetBuildVM{Label: bases[0]}})
	}
	return out
}

// basesOf are the reset points that a clone step for family can start from,
// after the steps before it, with an empty label for no reset. A reset of
// another family can be skipped, so an earlier one can be the last to run,
// unless it is for the same family.
func basesOf(before []recipe.Step, family string) []string {
	var bases, families []string
	for _, s := range slices.Backward(before) {
		if s.Type != "reset" || slices.Contains(families, s.Family) {
			continue
		}
		bases = append(bases, Reset{Label: s.Label}.label())
		if s.Family == "" || s.Family == family {
			return bases
		}
		families = append(families, s.Family)
	}
	return append(bases, "")
}
