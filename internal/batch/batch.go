// Package batch runs one action on several build VMs, one VM at a time:
// a USB stick that a recipe hands over can be in one VM only. Preflight comes
// first for every VM, phase by phase, so every check comes before the first question
// and every question before the first secret, and all of them before the
// first VM changes.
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
	// Preflight are the phases of the preflight, such as checks,
	// questions and secrets. They change nothing.
	Preflight []func() error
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

// Preflight runs the first phase of every job, then the second phase of
// every job, and so on. It stops at the first error. Nothing changed then.
func Preflight(jobs []Job) error {
	for phase := 0; ; phase++ {
		last := true
		for _, j := range jobs {
			if phase >= len(j.Preflight) {
				continue
			}
			last = false
			if err := j.Preflight[phase](); err != nil {
				return failure.Wrap(failure.KindOf(err), err, "%s", j.Name)
			}
		}
		if last {
			return nil
		}
	}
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

// Err is nil when every job ran and succeeded and the batch was not
// interrupted. Otherwise it names the failed jobs and the jobs that did not
// run. Its kind is the kind that every failed job shares; a mix of kinds,
// or an interrupt, gives failure.Failed.
func Err(results []Result, interrupted bool) error {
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
	if len(failed) == 0 && !interrupted {
		return nil
	}
	kind := failure.Failed
	if !interrupted && allSame(kinds) {
		kind = kinds[0]
	}
	var parts []string
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d build VMs failed: %s", len(failed), len(results), strings.Join(failed, ", ")))
	}
	if interrupted {
		part := "interrupted"
		if len(notRun) > 0 {
			part += "; not run: " + strings.Join(notRun, ", ")
		}
		parts = append(parts, part)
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
