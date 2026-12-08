package batch_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/batch"
	"github.com/hk9890/werft/internal/failure"
)

type world struct {
	log []string
	// failPreflight and failRun name a job and the error it gives.
	failPreflight map[string]error
	failRun       map[string]error
	// cancelIn names the job whose run is interrupted.
	cancelIn string
	cancel   context.CancelFunc
}

func (w *world) jobs(names ...string) []batch.Job {
	var jobs []batch.Job
	for _, n := range names {
		jobs = append(jobs, batch.Job{
			Name: n,
			Preflight: []func() error{
				func() error {
					w.log = append(w.log, "check "+n)
					return w.failPreflight[n]
				},
				func() error {
					w.log = append(w.log, "secrets "+n)
					return nil
				},
			},
			Run: func(context.Context) error {
				w.log = append(w.log, "run "+n)
				if n == w.cancelIn {
					w.cancel()
				}
				return w.failRun[n]
			},
		})
	}
	return jobs
}

func clock() func() time.Time {
	t := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	return func() time.Time { t = t.Add(time.Minute); return t }
}

func TestPreflightRunsPhaseByPhase(t *testing.T) {
	w := &world{}
	if err := batch.Preflight(w.jobs("a", "b")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"check a", "check b", "secrets a", "secrets b"}; !slices.Equal(w.log, want) {
		t.Errorf("log = %q, want %q", w.log, want)
	}
}

func TestPreflightStopsAtTheFirstError(t *testing.T) {
	w := &world{failPreflight: map[string]error{"b": failure.New(failure.NotFound, "no such domain")}}
	err := batch.Preflight(w.jobs("a", "b", "c"))
	if !failure.Is(err, failure.NotFound) || !strings.Contains(err.Error(), "b: no such domain") {
		t.Fatalf("err = %v, want the not_found of b", err)
	}
	if want := []string{"check a", "check b"}; !slices.Equal(w.log, want) {
		t.Errorf("log = %q, want %q", w.log, want)
	}
}

func TestAFailedJobDoesNotStopTheBatch(t *testing.T) {
	w := &world{failRun: map[string]error{"b": failure.New(failure.ChecksFailed, "checks failed")}}
	results := batch.Run(context.Background(), w.jobs("a", "b", "c"), clock())
	if want := []string{"run a", "run b", "run c"}; !slices.Equal(w.log, want) {
		t.Errorf("log = %q, want %q", w.log, want)
	}
	if !results[0].Ran || results[0].Err != nil || results[0].Took != time.Minute {
		t.Errorf("a = %+v", results[0])
	}
	err := batch.Err(results, false)
	if !failure.Is(err, failure.ChecksFailed) || err.Error() != "1 of 3 build VMs failed: b" {
		t.Errorf("err = %v (%s), want checks_failed for b", err, failure.KindOf(err))
	}
}

func TestAnInterruptStopsTheBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &world{cancelIn: "a", cancel: cancel, failRun: map[string]error{"a": failure.New(failure.Timeout, "interrupted")}}
	results := batch.Run(ctx, w.jobs("a", "b", "c"), clock())
	if want := []string{"run a"}; !slices.Equal(w.log, want) {
		t.Errorf("log = %q, want %q", w.log, want)
	}
	if results[1].Ran || results[2].Ran {
		t.Errorf("results = %+v, want b and c not run", results)
	}
	err := batch.Err(results, true)
	if !failure.Is(err, failure.Failed) || err.Error() != "1 of 3 build VMs failed: a; interrupted; not run: b, c" {
		t.Errorf("err = %v (%s)", err, failure.KindOf(err))
	}
}

func TestErrKind(t *testing.T) {
	ok := batch.Result{Name: "ok", Ran: true}
	timeout := batch.Result{Name: "t", Ran: true, Err: failure.New(failure.Timeout, "x")}
	plain := batch.Result{Name: "p", Ran: true, Err: errors.New("x")}
	tests := []struct {
		results     []batch.Result
		interrupted bool
		want        failure.Kind
	}{
		{[]batch.Result{ok, ok}, false, ""},
		{[]batch.Result{ok, timeout, timeout}, false, failure.Timeout},
		{[]batch.Result{timeout, plain}, false, failure.Failed},
		// Ctrl-C during the last job: nothing is left to not run.
		{[]batch.Result{ok, timeout}, true, failure.Failed},
		{[]batch.Result{ok, ok}, true, failure.Failed},
	}
	for _, tt := range tests {
		if got := failure.KindOf(batch.Err(tt.results, tt.interrupted)); got != tt.want {
			t.Errorf("Err(%+v, %v) kind = %q, want %q", tt.results, tt.interrupted, got, tt.want)
		}
	}
}
