package steps

import (
	"github.com/hk9890/werft/internal/failure"
	"github.com/hk9890/werft/internal/pipeline"
	"github.com/hk9890/werft/internal/recipe"
	"github.com/hk9890/werft/internal/resetpoint"
	"github.com/hk9890/werft/internal/virt"
)

// Provision runs the recipe on the build VM of r. After a run that succeeded,
// its cleanups included, it rolls the build VM back to the reset point that
// the clone started from. The build VM would else keep a second copy of the
// result until the next provision, which starts with the same reset. libvirt
// frees the space in the disk file at the revert.
func Provision(r *pipeline.Run, rec *recipe.Recipe) error {
	if err := pipeline.Execute(r, FromRecipe(rec)); err != nil {
		return err
	}
	if base := cloneBase(rec); base != "" {
		resetBuildVM(r, base)
	}
	return nil
}

// cloneBase is the reset point that the clone step starts from. It is empty
// without a clone step, and where the clone can start from no reset or from
// more than one reset point.
func cloneBase(rec *recipe.Recipe) string {
	for i, s := range rec.Steps {
		if s.Type != "clone" {
			continue
		}
		if bases := basesOf(rec.Steps[:i], s.Family); len(bases) == 1 {
			return bases[0]
		}
	}
	return ""
}

// resetBuildVM keeps the state of the build VM when the clone step was skipped,
// the clone has no reset point, or the build VM ran since the clone. A reset
// that fails is a warning: the clone holds the result.
func resetBuildVM(r *pipeline.Run, label string) {
	if r.Domain == r.BuildVM {
		return
	}
	points, err := r.H.Snapshots(r.Domain)
	if err == nil && len(points) == 0 {
		r.Printf("%s has no reset point, so %s keeps its state", r.Domain, r.BuildVM)
		return
	}
	if err == nil {
		err = resetpoint.CheckRevert(r.H, r.BuildVM, label)
	}
	var writes string
	if err == nil {
		writes, err = virt.LastWrites(r.H, r.BuildVM)
	}
	if err == nil && writes != r.CloneWrites {
		err = failure.New(failure.Conflict, "it ran after werft cloned it")
	}
	if err == nil {
		r.Printf("Resetting %s to '%s'; %s holds the result", r.BuildVM, label, r.Domain)
		err = resetpoint.Revert(r.H, r.BuildVM, label)
	}
	if err != nil {
		r.Printf("warning: %s is not reset and keeps the disk space of this run: %v", r.BuildVM, err)
	}
}
