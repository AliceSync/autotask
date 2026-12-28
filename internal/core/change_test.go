package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"autotask/internal/plan"
	"autotask/internal/run"
)

func versionSpec() plan.Spec {
	return plan.Spec{Name: "版本检查", Action: plan.Action{Type: "http", Request: &plan.Request{URL: "https://example.invalid/version"}},
		Policy: plan.Policy{SuccessEvent: "version.ready", SuccessData: "json", JSONPointer: "/version", OnlyOnChange: true, FailureEvent: "version.failed"}}
}

func versionSink(name string) plan.Spec {
	s := emit("delivered")
	s.Name = name
	s.Enabled = true
	s.Trigger = plan.Trigger{Type: "event", Event: name}
	s.Action.Event.Data = "{{event_data}}"
	return s
}

func TestOnlyOnChangePersistence(t *testing.T) {
	var value atomic.Value
	const first = "synthetic-change-value"
	value.Store(first)
	var f fake = func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Event != nil {
			return run.Result{}, nil
		}
		v := value.Load().(string)
		if v == "fail" {
			return run.Result{}, errors.New("failed source")
		}
		return run.Result{Payload: v}, nil
	}
	path := dir(t)
	start := func(path string) *Engine {
		x, err := startEngine(path, Limits{Workers: 2}, f)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := x.Close(); err != nil {
				t.Error(err)
			}
		})
		return x
	}
	e := start(path)
	src := save(t, e, versionSpec())
	try := func(want string, children int) {
		t.Helper()
		id, err := e.Run(src.ID, src.Revision, nil)
		if err != nil {
			t.Fatal(err)
		}
		status := "success"
		if value.Load() == "fail" {
			status = "failed"
		}
		res := waitRun(t, e, id, status)
		if !strings.Contains(res.Result.Summary, want) {
			t.Fatalf("missing %s in %s", want, res.Result.Summary)
		}
		count := 0
		for _, r := range e.Snapshot().Runs {
			if r.ParentID == id {
				waitRun(t, e, r.ID, "success")
				count++
			}
		}
		if count != children {
			t.Fatalf("got %d children, want %d", count, children)
		}
	}
	try("已提交 0", 0)
	sink := save(t, e, versionSink("version.ready"))
	save(t, e, versionSink("version.failed"))
	try("已提交 1", 1)
	try("未变化", 0)
	// Reopen an image of the live checkpoint plus journal without a clean
	// shutdown, and confirm neither raw event text nor its hash reaches the UI.
	image := dir(t)
	if err := os.Mkdir(image, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"state.json", journalName, "vault.key"} {
		raw, err := os.ReadFile(filepath.Join(path, name))
		if err != nil || bytes.Contains(raw, []byte(first)) {
			t.Fatal(name, err)
		}
		if err := os.WriteFile(filepath.Join(image, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	view, err := json.Marshal(e.Snapshot())
	if err != nil || bytes.Contains(view, []byte(first)) || bytes.Contains(view, []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(first))))) {
		t.Fatal("private comparison data leaked")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = start(image)
	try("未变化", 0)
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = start(path)
	try("未变化", 0)
	value.Store("fail")
	try("version.failed 已提交 1", 1)
	try("version.failed 已提交 1", 1)
	value.Store(first)
	try("未变化", 0)
	sink, err = e.Toggle(sink.ID, sink.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	value.Store("second")
	try("已提交 0", 0)
	if _, err = e.Toggle(sink.ID, sink.Revision, true); err != nil {
		t.Fatal(err)
	}
	try("已提交 1", 1)
	try("未变化", 0)
	value.Store(first)
	try("已提交 1", 1)
	src.Trigger = plan.Trigger{Type: "event", Event: "version.poll"}
	src.Name = "更新查询时间"
	src, err = e.Save(src.ID, src.Revision, src.Spec)
	if err != nil {
		t.Fatal(err)
	}
	src, err = e.Toggle(src.ID, src.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	try("未变化", 0)
	src.Policy.JSONPointer = "/new-version"
	src, err = e.Save(src.ID, src.Revision, src.Spec)
	if err != nil {
		t.Fatal(err)
	}
	try("已提交 1", 1)
	if err = e.Delete(src.ID, src.Revision); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = start(path)
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.state.LastSent) != 0 {
		t.Fatal("stale marker after deletion")
	}
}

func TestOnlyOnChangeBusyAndEdit(t *testing.T) {
	gate, release := context.WithCancel(context.Background())
	defer release()
	var block atomic.Bool
	var f fake = func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Event != nil && a.Event.Data == "block" || a.Request != nil && block.Load() {
			select {
			case <-gate.Done():
			case <-ctx.Done():
				return run.Result{}, ctx.Err()
			}
		}
		return run.Result{Payload: "same"}, nil
	}
	e, err := startEngine(dir(t), Limits{Workers: 2}, f)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task := save(t, e, versionSpec())
	save(t, e, versionSink("version.ready"))
	event, err := e.Fire(plan.Event{Name: "version.ready", Data: "block"})
	if err != nil || event.Queued != 1 {
		t.Fatal("block sink", err)
	}
	waitRun(t, e, event.IDs[0], "running")
	send := func() string {
		id, err := e.Run(task.ID, task.Revision, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if v := waitRun(t, e, send(), "success"); !strings.Contains(v.Result.Summary, "跳过 1") {
		t.Fatal("expected busy sink", v)
	}
	if v := waitRun(t, e, send(), "success"); !strings.Contains(v.Result.Summary, "跳过 1") {
		t.Fatal("a busy subscriber advanced the marker", v)
	}
	block.Store(true)
	id := send()
	waitRun(t, e, id, "running")
	task.Action.Request.URL = "https://example.invalid/new-source"
	task, err = e.Save(task.ID, task.Revision, task.Spec)
	if err != nil {
		t.Fatal(err)
	}
	release()
	waitRun(t, e, id, "success")
	waitFor(t, func() bool { e.mu.Lock(); defer e.mu.Unlock(); return len(e.active) == 0 })
	// Regardless of whether the old run found an available subscriber,
	// it cannot establish the baseline of the new revision.
	if v := waitRun(t, e, send(), "success"); !strings.Contains(v.Result.Summary, "已提交 1") {
		t.Fatal("stale marker", v)
	}
	if v := waitRun(t, e, send(), "success"); !strings.Contains(v.Result.Summary, "未变化") {
		t.Fatal("missing marker", v)
	}
}
