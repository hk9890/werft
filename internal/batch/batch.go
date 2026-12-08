// Package batch runs one action on several build VMs, one VM at a time:
// the key stick of a recipe can be in one VM only. Preflight comes first for
// every VM, so every question and secret comes before the first VM changes.
// A failed VM does not stop the batch; an interrupt does, after the VM that
// runs ends.
package batch

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hk9890/werft/internal/failure"
)

// Job is the action on one build VM.
type Job struct {
	Name string
	// Preflight checks, asks and reads secrets. It changes nothing.
	Preflight func() error
	Run       func(ctx context.Context) error
}

// Result is the outcome of one job. Ran is false for a job that the batch
// did not reach because it was interrupted.
type Result struct {
	Name string
	Ran  bool
	Err  error
	Took time.Duration
}

// Preflight calls the preflight of each job in order, and stops at the
// first error. Nothing changed then.
func Preflight(jobs []Job) error {
	for _, j := range jobs {
		if err := j.Preflight(); err != nil {
			return failure.Wrap(failure.KindOf(err), err, "%s", j.Name)
		}
	}
	return nil
}

// Run runs the jobs one after another. A failed job does not stop the
// batch. Once ctx ends, no further job starts.
func Run(ctx context.Context, jobs []Job, now func() time.Time) []Result {
	results := make([]Result, len(jobs))
	for i, j := range jobs {
		results[i].Name = j.Name
		if ctx.Err() != nil {
			continue
		}
		start := now()
		results[i].Err = j.Run(ctx)
		results[i].Ran = true
		results[i].Took = now().Sub(start)
	}
	return results
}

// Err is nil when every job ran and succeeded. Otherwise it names the
// failed jobs and the jobs that did not run. Its kind is the kind that
// every failed job shares; a mix of kinds, or a job that did not run, gives
// failure.Failed.
func Err(results []Result) error {
	var failed, notRun []string
	var kinds []failure.Kind
	for _, r := range results {
		switch {
		case !r.Ran:
			notRun = append(notRun, r.Name)
		case r.Err != nil:
			failed = append(failed, r.Name)
			kinds = append(kinds, failure.KindOf(r.Err))
		}
	}
	if len(failed) == 0 && len(notRun) == 0 {
		return nil
	}
	kind := failure.Failed
	if len(notRun) == 0 && allSame(kinds) {
		kind = kinds[0]
	}
	var parts []string
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d build VMs failed: %s", len(failed), len(results), strings.Join(failed, ", ")))
	}
	if len(notRun) > 0 {
		parts = append(parts, "interrupted; not run: "+strings.Join(notRun, ", "))
	}
	return failure.New(kind, "%s", strings.Join(parts, "; "))
}

func allSame(kinds []failure.Kind) bool {
	for _, k := range kinds {
		if k != kinds[0] {
			return false
		}
	}
	return true
}
