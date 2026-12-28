package core

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

func TestReviewedSubmissionIsIdempotent(t *testing.T) {
	var calls atomic.Int32
	emitted := make(chan string, 4)
	e := engine(t, func(_ context.Context, a plan.Action) (run.Result, error) {
		if calls.Add(1) <= 4 {
			emitted <- a.Event.Data
		}
		return run.Result{}, nil
	})
	spec := emit("review")
	spec.Params = map[string]string{"arg": "default"}
	spec.Action.Event.Data = "{{run_id}}\n{{arg}}"
	task := save(t, e, spec)
	args := map[string]string{"arg": "test\nline"}
	preview := func() Inspection {
		t.Helper()
		v, err := e.PreviewRun(task.ID, task.Revision, args)
		if err != nil || v.RunID == "" || v.Review == "" || v.Action.Event.Data != v.RunID+"\ntest\nline" {
			t.Fatal("preparation", err)
		}
		return v
	}
	p := preview()
	if len(e.Snapshot().Runs) != 0 || calls.Load() != 0 {
		t.Fatal("preview ran")
	}
	// Multiple retransmissions of a single user confirmation while a run
	// is being admitted, and after it has already completed.
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			id, err := e.RunReviewed(task.ID, task.Revision, args, p.Review)
			if err != nil || id != p.RunID {
				t.Errorf("repeat delivery: %s %v", id, err)
			}
		})
	}
	group.Wait()
	waitRun(t, e, p.RunID, "success")
	if id, err := e.RunReviewed(task.ID, task.Revision, args, p.Review); err != nil || id != p.RunID {
		t.Fatal("retry returned a different run", err)
	}
	if _, err := e.RunReviewed(task.ID, task.Revision, nil, p.Review); !errors.Is(err, ErrReviewChanged) {
		t.Fatal("review accepted changed parameters")
	}
	if len(e.Snapshot().Runs) != 1 || calls.Load() != 1 || <-emitted != p.Action.Event.Data {
		t.Fatal("retransmission duplicated the action or changed the rendered ID")
	}
	// A new intent may have exactly the same arguments.
	next := preview()
	if next.Review == p.Review || next.RunID == p.RunID {
		t.Fatal("reused previous preview")
	}
	if err := e.Pause(true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunReviewed(task.ID, task.Revision, args, next.Review); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	if err := e.Pause(false); err != nil {
		t.Fatal(err)
	}
	if id, err := e.RunReviewed(task.ID, task.Revision, args, next.Review); err != nil || id != next.RunID {
		t.Fatal("non-admitted submission was consumed", err)
	}
	waitRun(t, e, next.RunID, "success")
	if len(e.Snapshot().Runs) != 2 || calls.Load() != 2 || <-emitted != next.Action.Event.Data {
		t.Fatal("separate confirmation lost")
	}
	// Expired receipts always fail closed, including an already used one.
	unused := preview()
	for range len(e.reviews) {
		preview()
	}
	for _, token := range []string{p.Review, unused.Review, "", p.RunID, "bogus"} {
		if _, err := e.RunReviewed(task.ID, task.Revision, args, token); !errors.Is(err, ErrReviewExpired) {
			t.Fatal("invalid or forgotten receipt accepted", err)
		}
	}
	if len(e.Snapshot().Runs) != 2 || calls.Load() != 2 {
		t.Fatal("expired receipt replayed")
	}
}

func TestReviewRestartAndLinkedTargets(t *testing.T) {
	base := dir(t)
	runner := fake(func(_ context.Context, _ plan.Action) (run.Result, error) {
		return run.Result{}, nil
	})
	open := func() *Engine {
		e, err := startEngine(base, Limits{Workers: 1}, runner)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := e.Close(); err != nil {
				t.Error(err)
			}
		})
		return e
	}
	e := open()
	spec := emit("delivered")
	spec.Enabled = true
	spec.Trigger = plan.Trigger{Type: "event", Event: "delivered"}
	spec.Policy.SuccessEvent = "ok"
	spec.Policy.FailureEvent = "fail"
	source := save(t, e, spec)
	for _, name := range []string{"ok", "fail", "delivered", "other"} {
		s := emit("after")
		s.Enabled = true
		s.Name = name
		s.Trigger = plan.Trigger{Type: "event", Event: name}
		save(t, e, s)
	}
	v, err := e.PreviewRun(source.ID, source.Revision, nil)
	if err != nil || len(v.Subscribers) != 3 {
		t.Fatal(v.Subscribers, err)
	}
	for _, sub := range v.Subscribers {
		if sub.TaskID == source.ID || sub.Name != sub.Event || sub.Name == "other" || sub.Revision != 1 {
			t.Fatal(sub)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	if _, err = e.RunReviewed(source.ID, source.Revision, nil, v.Review); !errors.Is(err, ErrReviewExpired) || len(e.Snapshot().Runs) != 0 {
		t.Fatal("restart admitted outdated approval", err)
	}
}

func TestEquivalentSchedulesKeepNext(t *testing.T) {
	e := engine(t, func(_ context.Context, _ plan.Action) (run.Result, error) { return run.Result{}, nil })
	s := emit("retain")
	s.Enabled = true
	s.Trigger = plan.Trigger{Type: "interval", Every: 3600}
	task := save(t, e, s)
	s.Trigger.Zone = "UTC"
	updated, err := e.Save(task.ID, task.Revision, s)
	if err != nil || updated.Next == nil || !task.Next.Equal(*updated.Next) {
		t.Fatal("interval reset on zone change", err)
	}
	a := plan.Trigger{Type: "weekly", Days: []int{0, 3, 1}, Clock: "16:30"}
	b := plan.Trigger{Type: "weekly", Days: []int{1, 3, 0}, Clock: "16:30", Zone: "Local"}
	if !sameTrigger(a, b) {
		t.Error("weekly order reset the schedule")
	}
	b.Days = []int{1, 3}
	if sameTrigger(a, b) {
		t.Error("real weekly change ignored")
	}
}

func TestReviewStorageFailureAndRetryRecovery(t *testing.T) {
	var attempts atomic.Int32
	e := engine(t, func(_ context.Context, _ plan.Action) (run.Result, error) {
		if attempts.Add(1) == 1 {
			return run.Result{}, context.DeadlineExceeded
		}
		return run.Result{}, nil
	})
	spec := emit("recover")
	spec.Policy = plan.Policy{Retries: 1, Backoff: 3600}
	task := save(t, e, spec)
	p, err := e.PreviewRun(task.ID, task.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := e.db.path
	// Point only the isolated store at a nonexistent subdirectory. Restore
	// its original path before cleanup even when a test assertion fails.
	setPath := func(dir string) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.db.path = dir
	}
	defer setPath(path)
	setPath(path + "/offline")
	submit := func() (string, error) { return e.RunReviewed(task.ID, task.Revision, nil, p.Review) }
	if _, err = submit(); !errors.Is(err, ErrStorage) {
		t.Fatal("submission lost its error", err)
	}
	if view := e.Snapshot(); !view.Fault || len(view.Runs) != 0 || attempts.Load() != 0 {
		t.Fatal("started despite storage failure")
	}
	setPath(path)
	e.tick(time.Now())
	id, err := submit()
	if err != nil || id != p.RunID {
		t.Fatal("review consumed on failed write", err)
	}
	r := waitRun(t, e, id, "retrying")
	if r.RetryLog == nil || len(*r.RetryLog) != 1 || !(*r.RetryLog)[0].Timeout {
		t.Fatal("timeout not captured")
	}
	setPath(path + "/offline")
	if err = e.Pause(true); !errors.Is(err, ErrStorage) {
		t.Fatal("expected another write failure", err)
	}
	e.mu.Lock()
	e.active[task.ID].retryAt = time.Now().Add(-time.Second)
	e.cond.Broadcast()
	e.mu.Unlock()
	e.tick(time.Now())
	if view := e.Snapshot(); !view.Fault || view.Paused || view.Running != 0 || attempts.Load() != 1 {
		t.Fatal("retry during storage fault")
	}
	setPath(path)
	e.tick(time.Now())
	r = waitRun(t, e, id, "success")
	again, err := submit()
	if err != nil || again != id || r.Attempts != 2 || attempts.Load() != 2 || len(e.Snapshot().Runs) != 1 {
		t.Fatal("failed to resume exact reviewed execution", err)
	}
}
