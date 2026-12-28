package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

func fileTask(name string) plan.Spec {
	return plan.Spec{Name: name, Action: plan.Action{Type: "http", Request: &plan.Request{URL: "https://example.invalid/file"}, Output: &plan.Output{Type: "file", SaveAs: name + ".bin"}}}
}
func submit(t *testing.T, e *Engine, s plan.Spec) string {
	t.Helper()
	task := save(t, e, s)
	id, err := e.Run(task.ID, task.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func TestLiveLimitsSkipBusyCategory(t *testing.T) {
	dir := dir(t)
	e, err := newEngine(dir, 3, fake(func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Type == "event" {
			return run.Result{}, nil
		}
		<-ctx.Done()
		return run.Result{}, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	before := e.Snapshot().Limits
	if before.Workers != 3 || before.Downloads != 4 || before.Connections != 8 || before.Revision != 0 {
		t.Fatal(before)
	}
	for _, l := range []Limits{{Workers: 0, Downloads: 2, Connections: 4}, {Workers: 1, Downloads: 17, Connections: 4}, {Workers: 2, Downloads: 3, Connections: 33}} {
		if _, err := e.SetLimits(l); err == nil {
			t.Fatal("invalid policy")
		}
	}
	policy, err := e.SetLimits(Limits{Workers: 3, Downloads: 1, Connections: 2})
	if err != nil || policy.Revision != 1 {
		t.Fatal(policy, err)
	}
	if _, err = e.SetLimits(before); !errors.Is(err, ErrConflict) {
		t.Fatal("stale limits")
	}
	first := submit(t, e, fileTask("first"))
	waitRun(t, e, first, "running")
	next := submit(t, e, fileTask("second"))
	waitRun(t, e, submit(t, e, emit("free")), "success")
	waitRun(t, e, next, "queued")
	policy.Downloads = 2
	policy, err = e.SetLimits(policy)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, next, "running")
	policy.Workers = 1
	policy, err = e.SetLimits(policy)
	if err != nil {
		t.Fatal(err)
	}
	s := e.Snapshot()
	if s.Downloading != 2 || s.Running != 2 || s.Workers != 1 || s.Limits != policy {
		t.Fatal(s.Limits, s.Downloading, s.Running)
	}
	event := submit(t, e, emit("waiting"))
	if err = e.Cancel(first); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, first, "cancelled")
	waitRun(t, e, event, "queued")
	if err = e.Cancel(next); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, event, "success")
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}

	again, err := OpenWithLimits(dir, Limits{Connections: 1}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	override := policy
	override.Connections = 1
	if got := again.Snapshot().Limits; got != override {
		t.Fatal("override", got)
	}
	if err = again.Close(); err != nil {
		t.Fatal(err)
	}
	again, err = OpenWithLimits(dir, Limits{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := again.Snapshot().Limits; got != policy {
		t.Fatal("lost saved limits", got)
	}
}
func TestCloseWithWaitingTransfers(t *testing.T) {
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		<-ctx.Done()
		return run.Result{}, ctx.Err()
	})
	for _, name := range []string{"first", "second", "third"} {
		submit(t, e, fileTask(name))
	}
	done := make(chan error, 1)
	go func() { done <- e.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown deadlocked")
	}
	s := e.Snapshot()
	if s.Running != 0 || s.Downloading != 0 {
		t.Fatal("working after shutdown")
	}
	for _, r := range s.Runs {
		if r.Status != "cancelled" {
			t.Fatal(r.Status)
		}
	}
}
