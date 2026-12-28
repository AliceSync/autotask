package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

func TestRetryReleasesCapacity(t *testing.T) {
	var attempts atomic.Int32
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Output != nil && a.Output.SaveAs == "blocked.bin" {
			attempts.Add(1)
			return run.Result{HTTPStatus: 503, Output: "discarded attempt body"}, errors.New("temporary failure")
		}
		return run.Result{}, nil
	})
	_, err := e.SetLimits(Limits{Workers: 1, Downloads: 1, Connections: 1})
	if err != nil {
		t.Fatal(err)
	}
	s := fileTask("blocked")
	s.Policy = plan.Policy{Retries: 2, Backoff: 60}
	task := save(t, e, s)
	id, err := e.Run(task.ID, task.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	retry := waitRun(t, e, id, "retrying")
	if retry.RetryAt == nil || time.Until(*retry.RetryAt) < 55*time.Second || retry.Attempts != 1 || retry.Error != "temporary failure" {
		t.Fatalf("bad retry details: %+v", retry)
	}
	if retry.RetryLog == nil || len(*retry.RetryLog) != 1 || (*retry.RetryLog)[0].Wait != 60 || (*retry.RetryLog)[0].HTTPStatus != 503 {
		t.Fatal("missing failure history")
	}
	(*retry.RetryLog)[0].Wait = 0
	*retry.RetryAt = time.Time{}
	if view := e.Snapshot(); view.Runs[0].RetryAt == nil || view.Runs[0].RetryAt.IsZero() {
		t.Fatal("retry timestamp leaked a writable reference")
	}
	if view := e.Snapshot(); view.Running != 0 || view.Downloading != 0 {
		t.Fatalf("retry wait occupies %d workers and %d download slots", view.Running, view.Downloading)
	}
	if _, err = e.Run(task.ID, task.Revision, nil); !errors.Is(err, ErrBusy) {
		t.Fatal("same task must remain busy while waiting", err)
	}
	waitRun(t, e, submit(t, e, fileTask("ready")), "success")
	waitRun(t, e, submit(t, e, emit("ready")), "success")
	if err = e.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if rec := waitRun(t, e, id, "cancelled"); rec.Attempts != 1 || attempts.Load() != 1 || rec.RetryAt != nil || rec.RetryLog == nil || (*rec.RetryLog)[0].Wait != 60 {
		t.Fatalf("unexpected replay %+v", rec)
	}
}

func TestRetryRetainsAdmissionAndRespectsNewLimits(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	release := make(chan struct{})
	var attempts atomic.Int32
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Output.SaveAs == "other.bin" {
			close(hold)
			select {
			case <-ctx.Done():
				return run.Result{}, ctx.Err()
			case <-release:
				return run.Result{}, nil
			}
		}
		if attempts.Add(1) == 1 {
			return run.Result{HTTPStatus: 503, Output: "discarded attempt body"}, errors.New("temporary failure")
		}
		if a.Request.Headers[0].Value != "Bearer original" {
			return run.Result{}, errors.New("credential changed")
		}
		return run.Result{}, nil
	})
	if err := e.PutSecret("K", "original"); err != nil {
		t.Fatal(err)
	}
	s := fileTask("retry")
	s.Action.Request.Headers = []plan.Header{{Name: "Authorization", Value: "Bearer {{secret.K}}"}}
	s.Policy = plan.Policy{Retries: 1, Backoff: 1}
	id := submit(t, e, s)
	original := waitRun(t, e, id, "retrying")
	if err := e.PutSecret("K", "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetLimits(Limits{Workers: 2, Downloads: 1, Connections: 1}); err != nil {
		t.Fatal(err)
	}
	next := submit(t, e, fileTask("other"))
	select {
	case <-hold:
	case <-time.After(3 * time.Second):
		t.Fatal("second download never started")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	// Wait through the retry deadline. The other file owns the only download slot.
	<-time.After(time.Until(*original.RetryAt) + 300*time.Millisecond)
	if attempts.Load() != 1 || e.Snapshot().Running != 1 {
		t.Fatal("retry bypassed the new limit or kept a slot")
	}
	close(release)
	waitRun(t, e, next, "success")
	rec := waitRun(t, e, id, "success")
	if rec.RetryLog == nil || len(*rec.RetryLog) != 1 || (*rec.RetryLog)[0].Wait != 1 || (*rec.RetryLog)[0].HTTPStatus != 503 || rec.Result.Output != "" || rec.Error != "" || e.Snapshot().Runs[0].RetryLog != nil {
		t.Fatal("lost failed attempt or leaked its output")
	}
	if !rec.Started.Equal(*original.Started) || rec.Attempts != 2 || rec.RetryAt != nil || !e.Snapshot().Paused {
		t.Fatalf("lost admission snapshot: %+v", rec)
	}
}

func TestRetryCloseDoesNotWaitOrReplay(t *testing.T) {
	root := dir(t)
	var count atomic.Int32
	runOnce := fake(func(ctx context.Context, a plan.Action) (run.Result, error) {
		count.Add(1)
		return run.Result{}, errors.New("temporary")
	})
	e, err := startEngine(root, Limits{}, runOnce)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := emit("quitting")
	s.Policy = plan.Policy{Retries: 4, Backoff: 3600}
	id := submit(t, e, s)
	waitRun(t, e, id, "retrying")
	stop := make(chan error, 1)
	go func() { stop <- e.Close() }()
	select {
	case err = <-stop:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retry prevented shutdown")
	}
	again, err := startEngine(root, Limits{}, runOnce)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	rec := waitRun(t, again, id, "cancelled")
	if rec.RetryAt != nil || rec.Attempts != 1 || count.Load() != 1 || rec.RetryLog == nil || len(*rec.RetryLog) != 1 || (*rec.RetryLog)[0].Wait != 3600 {
		t.Fatal("retry continued after stop")
	}
}

// A whole event fan-out can fail together. A waiting retry should use the
// queue allowance, not the idle worker that could serve a healthy task.
func TestRetryQueueCapacity(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	ready := make(chan struct{})
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Event.Name == "delayed" {
			attempts.Add(1)
			return run.Result{}, errors.New("temporary")
		}
		select {
		case <-ready:
			return run.Result{}, nil
		case <-ctx.Done():
			return run.Result{}, ctx.Err()
		}
	})
	for range queueLimit {
		s := emit("delayed")
		s.Trigger = plan.Trigger{Type: "event", Event: "fanout"}
		s.Enabled = true
		s.Policy = plan.Policy{Retries: 1, Backoff: 3600}
		save(t, e, s)
	}
	healthy := save(t, e, emit("healthy"))
	extra := save(t, e, emit("extra"))
	d, err := e.Fire(plan.Event{Name: "fanout"})
	if err != nil || d.Queued != queueLimit {
		t.Fatal(d, err)
	}
	waitFor(t, func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return attempts.Load() == queueLimit && e.running == 0
	})
	id, err := e.Run(healthy.ID, healthy.Revision, nil)
	if err != nil {
		t.Fatalf("idle worker blocked by retries: %v", err)
	}
	waitRun(t, e, id, "running")
	if _, err = e.Run(extra.ID, extra.Revision, nil); !errors.Is(err, ErrFull) {
		t.Fatal("exceeded total admission limit", err)
	}
	close(ready)
	waitRun(t, e, id, "success")
	second, err := e.Run(extra.ID, extra.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, second, "success")
	if attempts.Load() != queueLimit {
		t.Fatal("premature retry")
	}
}
