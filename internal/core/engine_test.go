package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

type fake func(context.Context, plan.Action) (run.Result, error)

func (f fake) Capabilities() plan.Capabilities                           { return plan.Capabilities{Exec: true, UTLS: true} }
func (f fake) Do(ctx context.Context, a plan.Action) (run.Result, error) { return f(ctx, a) }
func dir(t *testing.T) string                                            { return filepath.Join(t.TempDir(), "private") }
func engine(t *testing.T, f fake) *Engine {
	t.Helper()
	e, err := startEngine(dir(t), Limits{Workers: 1}, f)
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
func emit(name string) plan.Spec {
	return plan.Spec{Name: "Task " + name, Trigger: plan.Trigger{Type: "manual"}, Action: plan.Action{Type: "event", Event: &plan.Event{Name: name}}}
}
func save(t *testing.T, e *Engine, s plan.Spec) plan.Task {
	t.Helper()
	task, err := e.Save("", 0, s)
	if err != nil {
		t.Fatal(err)
	}
	return task
}
func waitFor(t *testing.T, until func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if until() {
			return
		}
	}
	t.Fatal("timed out")
}
func waitRun(t *testing.T, e *Engine, id, status string) Record {
	t.Helper()
	var r Record
	waitFor(t, func() bool {
		r, _ = e.Record(id)
		if r.Ended != nil && r.Status != status {
			t.Fatalf("wanted %s, got %+v", status, r)
		}
		return r.Status == status
	})
	return r
}
func TestQueueAndConcurrentTriggers(t *testing.T) {
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		<-ctx.Done()
		return run.Result{}, ctx.Err()
	})
	task := save(t, e, emit("hello"))
	next := save(t, e, emit("other"))
	var wg sync.WaitGroup
	ids := make(chan string, 30)
	for range 30 {
		wg.Go(func() {
			id, err := e.Run(task.ID, task.Revision, nil)
			if err == nil {
				ids <- id
			} else if !errors.Is(err, ErrBusy) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(ids) != 1 {
		t.Fatalf("admitted %d", len(ids))
	}
	id := <-ids
	waitRun(t, e, id, "running")
	if err := e.Delete(task.ID, task.Revision); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	queued, err := e.Run(next.ID, next.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, queued, "queued")
	if err = e.Cancel(queued); err != nil {
		t.Fatal(err)
	}
	if waitRun(t, e, queued, "cancelled").Attempts != 0 {
		t.Error("queued job started")
	}
	if err = e.Cancel(id); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "cancelled")
	if err = e.Delete(task.ID, task.Revision); err != nil {
		t.Fatal(err)
	}
}
func TestCycleAndPersistence(t *testing.T) {
	root := dir(t)
	e, err := Open(root, Options{Limits: Limits{Workers: 2}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if other, err := Open(root, Options{Limits: Limits{Workers: 2}}); err == nil {
		other.Close()
		t.Fatal("accepted concurrent instance")
	}
	for _, pair := range [][2]string{{"first", "second"}, {"second", "first"}} {
		s := emit(pair[1])
		s.Enabled = true
		s.Trigger = plan.Trigger{Type: "event", Event: pair[0]}
		s.Action.Event.Data = "{{event_data}}"
		save(t, e, s)
	}
	report, err := e.Fire(plan.Event{Name: "first", Data: "test"})
	if err != nil || report.Queued != 1 {
		t.Fatal(report, err)
	}
	waitFor(t, func() bool {
		snap := e.Snapshot()
		return len(snap.Runs) == 2 && snap.Runs[0].Status == "success" && snap.Runs[1].Status == "success"
	})
	snap := e.Snapshot()
	if snap.Runs[0].ParentID != report.IDs[0] || !strings.Contains(snap.Runs[0].Result.Summary, "跳过 1") {
		t.Error(snap.Runs)
	}
	if err = e.Pause(true); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Fire(plan.Event{Name: "first"}); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e2, err := Open(root, Options{Limits: Limits{Workers: 2}})
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	view := e2.Snapshot()
	if len(view.Tasks) != 2 || !view.Paused || len(view.Runs) != 2 {
		t.Error(view)
	}
}
func TestRecovery(t *testing.T) {
	root := dir(t)
	e, err := Open(root, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	spec := emit("tick")
	spec.Trigger = plan.Trigger{Type: "once", At: time.Now().Add(time.Hour).Format(time.RFC3339)}
	spec.Enabled = true
	task := save(t, e, spec)
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate a previous interrupted process and an overdue once-only job.
	s := e.state.clone()
	past := time.Now().Add(-time.Hour)
	s.Tasks[0].Next = &past
	s.Tasks[0].Trigger.At = past.Format(time.RFC3339)
	s.Runs = []Record{{ID: "old", Status: "running", Queued: past, TaskID: task.ID}}
	if err = e.db.save(s); err != nil {
		t.Fatal(err)
	}
	e2, err := Open(root, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e2, "old", "interrupted")
	waitFor(t, func() bool { v := e2.Snapshot(); return len(v.Runs) == 2 && v.Runs[0].Status == "success" })
	item, err := e2.Task(task.ID)
	if err != nil || item.Enabled || item.Next != nil {
		t.Fatal(item, err)
	}
	if err = e2.Close(); err != nil {
		t.Fatal(err)
	}
	e3, err := Open(root, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer e3.Close()
	e3.tick(time.Now().Add(time.Hour))
	if len(e3.Snapshot().Runs) != 2 {
		t.Error("one-off replayed")
	}
}
func TestRetryAndTimeout(t *testing.T) {
	t.Parallel()
	var count atomic.Int32
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Event.Name == "slow" {
			<-ctx.Done()
			return run.Result{}, errors.New("timeout")
		}
		if count.Add(1) == 1 {
			return run.Result{}, errors.New("temporary")
		}
		return run.Result{Summary: a.Event.Data}, nil
	})
	s := emit("ok")
	s.Params = map[string]string{"text": "old"}
	s.Action.Event.Data = "{{text}}"
	s.Policy = plan.Policy{Timeout: 3, Retries: 1, Backoff: 1}
	task := save(t, e, s)
	id, err := e.Run(task.ID, task.Revision, map[string]string{"text": "override"})
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "retrying")
	s.Name = "new"
	if _, err = e.Save(task.ID, 1, s); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Save(task.ID, 1, s); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	result := waitRun(t, e, id, "success")
	if result.Attempts != 2 || result.Result.Summary != "override" || result.Name == "new" {
		t.Error(result)
	}
	slow := emit("slow")
	slow.Policy.Timeout = 1
	task = save(t, e, slow)
	id, err = e.Run(task.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "timeout")
}
func TestSecretsAndDiskFailure(t *testing.T) {
	const secret = "prefix-private-long-token"
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Request.Headers[0].Value != "Bearer "+secret {
			t.Error("bad secret")
		}
		return run.Result{Output: "copy " + secret}, nil
	})
	s := plan.Spec{Name: "auth", Action: plan.Action{Type: "http", Request: &plan.Request{URL: "https://example.invalid/path", Headers: []plan.Header{{Name: "Authorization", Value: "Bearer {{secret.API}}"}}}}}
	task := save(t, e, s)
	if _, err := e.Run(task.ID, 1, nil); err == nil {
		t.Error("missing key")
	}
	if err := e.PutSecret("API", secret); err != nil {
		t.Fatal(err)
	}
	id, err := e.Run(task.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "success")
	path := e.db.path
	b, _ := os.ReadFile(filepath.Join(path, "state.json"))
	view, _ := json.Marshal(e.Snapshot())
	if strings.Contains(string(b), secret) || strings.Contains(string(view), secret) {
		t.Fatal("leaked secret")
	}
	e.mu.Lock()
	e.db.path = filepath.Join(path, "nonexistent")
	e.mu.Unlock()
	if _, err = e.Run(task.ID, 1, nil); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	if len(e.Snapshot().Runs) != 1 {
		t.Error("uncommitted job visible")
	}
	e.mu.Lock()
	e.db.path = path
	e.mu.Unlock()
	e.tick(time.Now())
	if e.Snapshot().Fault {
		t.Fatal("did not recover")
	}
}
func TestHistoryLimit(t *testing.T) {
	s := state{}
	s.Runs = append(s.Runs, Record{ID: "active"})
	now := time.Now()
	for i := range maxHistory + 4 {
		s.Runs = append(s.Runs, Record{ID: fmt.Sprint(i), Ended: &now})
	}
	s.trim()
	if len(s.Runs) != maxHistory+1 || s.Runs[0].ID != "active" {
		t.Error("trim")
	}
}
func TestCorruptStoreNeverOverwritten(t *testing.T) {
	root := dir(t)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "state.json")
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if db, err := Open(root, Options{Limits: Limits{Workers: 1}}); err == nil {
		db.Close()
		t.Fatal("invalid data accepted")
	}
	if data, _ := os.ReadFile(path); string(data) != "bad" {
		t.Fatal("original overwritten")
	}
}

func TestInspectDoesNotUseTheSecretOrRun(t *testing.T) {
	e := engine(t, func(context.Context, plan.Action) (run.Result, error) {
		t.Error("ran during inspection")
		return run.Result{}, nil
	})
	const marker = "value-not-for-preview"
	if err := e.PutSecret("API", marker); err != nil {
		t.Fatal(err)
	}
	spec := plan.Spec{Name: "preview", Params: map[string]string{"city": "A & B"}, Action: plan.Action{Type: "http", Request: &plan.Request{URL: "https://example.invalid/?q={{url:city}}", Method: "POST", Headers: []plan.Header{{Name: "Authorization", Value: "Bearer {{secret.API}}"}, {Name: "Content-Type", Value: "application/json"}}, Body: "not-json"}}}
	result, err := e.Inspect(spec)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(result)
	if strings.Contains(string(b), marker) || len(result.Warnings) != 1 || !strings.Contains(result.Action.Request.URL, "A+%26+B") || !strings.Contains(string(b), "MASKED_API") {
		t.Error(string(b))
	}
	if view := e.Snapshot(); len(view.Runs) != 0 || len(view.Tasks) != 0 {
		t.Fatal("inspection mutated task state")
	}
	spec.Action.Request.URL = "https://127.0.0.1:4000/"
	if v, err := e.Inspect(spec); err != nil || len(v.Warnings) < 2 {
		t.Error("did not flag literal private host", v, err)
	}
}
func TestImmutableSnapshots(t *testing.T) {
	e := engine(t, func(_ context.Context, a plan.Action) (run.Result, error) {
		return run.Result{Summary: a.Event.Data}, nil
	})
	s := emit("example")
	s.Action.Event.Data = "{{key}}"
	s.Params = map[string]string{"key": "initial"}
	task := save(t, e, s)
	task.Params["key"] = "mutated"
	s.Action.Event.Data = "mutated"
	copy, err := e.Task(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	copy.Action.Event.Name = "mutated"
	id, err := e.Run(task.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := waitRun(t, e, id, "success"); got.Result.Summary != "initial" {
		t.Error(got)
	}
}
func TestRealOnceAndOverlap(t *testing.T) {
	t.Parallel()
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Event.Name == "sleep" {
			<-ctx.Done()
			return run.Result{}, ctx.Err()
		}
		return run.Result{Summary: "fired"}, nil
	})
	spec := emit("once")
	spec.Trigger = plan.Trigger{Type: "once", At: time.Now().Add(300 * time.Millisecond).Format(time.RFC3339Nano)}
	spec.Enabled = true
	task := save(t, e, spec)
	waitFor(t, func() bool {
		v := e.Snapshot()
		return len(v.Runs) == 1 && v.Runs[0].Status == "success"
	})
	after, _ := e.Task(task.ID)
	if after.Enabled || after.Next != nil || after.Revision != 2 {
		t.Fatal(after)
	}
	loop := emit("sleep")
	loop.Trigger = plan.Trigger{Type: "interval", Every: 120}
	loop.Enabled = true
	second := save(t, e, loop)
	e.tick(second.Next.Add(90 * time.Second))
	waitFor(t, func() bool { view := e.Snapshot(); return view.Runs[0].Status == "running" })
	e.tick(second.Next.Add(121 * time.Second))
	view := e.Snapshot()
	if view.Runs[0].Status != "skipped" || len(view.Runs) != 3 {
		t.Fatal(view.Runs)
	}
}
func TestConcurrentReadTriggerAndStop(t *testing.T) {
	t.Parallel()
	var running, peak atomic.Int32
	path := dir(t)
	e, err := startEngine(path, Limits{Workers: 4}, fake(func(ctx context.Context, a plan.Action) (run.Result, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		select {
		case <-ctx.Done():
			return run.Result{}, ctx.Err()
		case <-time.After(7 * time.Millisecond):
			return run.Result{}, nil
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for i := range 16 {
		s := emit(fmt.Sprintf("subscriber.%d", i))
		s.Enabled = true
		s.Trigger = plan.Trigger{Type: "event", Event: "all"}
		save(t, e, s)
	}
	var wg sync.WaitGroup
	var submitted atomic.Int32
	for range 12 {
		wg.Go(func() {
			report, err := e.Fire(plan.Event{Name: "all", Data: "foo"})
			if err != nil {
				t.Error(err)
				return
			}
			submitted.Add(int32(report.Queued))
			v := e.Snapshot()
			for _, item := range v.Tasks {
				if _, err := e.Task(item.ID); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if submitted.Load() < 16 {
		t.Errorf("admitted %d jobs", submitted.Load())
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if peak.Load() > 4 || running.Load() != 0 {
		t.Error("worker bound or shutdown failure")
	}
	e2, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	view := e2.Snapshot()
	if len(view.Runs) != int(submitted.Load()) {
		t.Error(len(view.Runs), submitted.Load())
	}
	for _, r := range view.Runs {
		if r.Ended == nil || (r.Status != "success" && r.Status != "cancelled") {
			t.Errorf("record left active %+v", r)
		}
	}
}

func TestStateFormatRejectedWithoutOverwrite(t *testing.T) {
	root := dir(t)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "state.json")
	raw := []byte(`{"version":3,"tasks":[],"runs":[],"vault":{}}`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if e, err := Open(root, Options{}); err == nil {
		e.Close()
		t.Fatal("previous private state accepted")
	} else if !strings.Contains(err.Error(), "-data") {
		t.Error("missing recovery hint", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(raw) {
		t.Fatal("state file changed", err)
	}
	for _, file := range []string{"vault.key", "downloads", journalName} {
		if _, err := os.Lstat(filepath.Join(root, file)); !os.IsNotExist(err) {
			t.Fatal("created new state", file, err)
		}
	}
	valid := state{Version: schemaVersion}
	for _, log := range []RetryLog{
		{},
		{{Started: time.Now(), Wait: 0}},
		{{Started: time.Now(), Wait: 1, DurationMS: -1}},
		{{Wait: 1}},
		make(RetryLog, 6),
	} {
		valid.Runs = []Record{{Attempts: 6, RetryLog: &log}}
		if validateState(valid) == nil {
			t.Error("malformed retry log accepted")
		}
	}
}
