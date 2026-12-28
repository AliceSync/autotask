package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

type observePusher struct {
	fake
	send func(context.Context, plan.Channel, run.Notification) (int, error)
}

func (p observePusher) Push(ctx context.Context, c plan.Channel, m run.Notification) (int, error) {
	return p.send(ctx, c, m)
}
func deliveryDone(t *testing.T, e *Engine, id string, n int) Record {
	t.Helper()
	var done Record
	waitFor(t, func() bool {
		done, _ = e.Record(id)
		if done.Notifications == nil || len(done.Notifications.Deliveries) != n {
			return false
		}
		for _, d := range done.Notifications.Deliveries {
			if d.State == "queued" {
				return false
			}
		}
		return true
	})
	return done
}

func TestDeliveryLifecycle(t *testing.T) {
	const marker = "do-not-output"
	path := dir(t)
	var calls, actions atomic.Int32
	requests := make(chan attemptNotice, 16)
	gate := make(chan struct{})
	first := make(chan struct{}, 4)
	p := observePusher{
		fake: func(ctx context.Context, a plan.Action) (run.Result, error) {
			actions.Add(1)
			if a.Request != nil && strings.HasSuffix(a.Request.URL, "fail") {
				return run.Result{}, errors.New(marker)
			}
			if a.Request != nil && strings.HasSuffix(a.Request.URL, "retry") && actions.Load() == 1 {
				return run.Result{}, errors.New("temporary")
			}
			return run.Result{Output: marker, HTTPStatus: 200}, nil
		},
		send: func(ctx context.Context, c plan.Channel, n run.Notification) (int, error) {
			if n.Status == "test" {
				return 201, nil
			}
			calls.Add(1)
			requests <- attemptNotice{channel: c, message: n}
			if c.ID == "global" {
				return 503, errors.New("provider failed")
			}
			first <- struct{}{}
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-gate:
				return 200, nil
			}
		},
	}
	e, err := startEngine(path, Limits{Workers: 1}, p)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.PutSecret("DEST", "only-a-local-fixture"); err != nil {
		t.Fatal(err)
	}
	global := plan.Network{Proxy: plan.Proxy{Mode: "custom", URL: "https://gateway.invalid"}, DNS: plan.Resolver{Mode: "doh", URL: "https://resolve.invalid/q"}}
	settings := Settings{Network: global, Notify: &plan.Notify{Mode: "custom", Channels: []string{"task", "global"}, On: []string{"failure", "success"}, Title: "{{task}} {{status}}", Message: "{{run_id}} {{attempts}} {{bytes}}"}, Channels: []plan.Channel{
		{ID: "task", Name: "Task channel", Type: "bark", URL: "https://bark.invalid", SecretRef: "{{secret.DEST}}"},
		{ID: "global", Name: "Global channel", Type: "ntfy", URL: "https://ntfy.invalid", Topic: "jobs", Network: plan.Network{Proxy: plan.Proxy{Mode: "global"}, DNS: plan.Resolver{Mode: "global"}}},
	}}
	saved, err := e.SetSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	settings.Channels[1].Name = "edited"
	settings.Notify.On[0] = "cancelled"
	if e.DeleteSecret("DEST") == nil {
		t.Fatal("removed channel secret")
	}
	route := plan.Network{Proxy: plan.Proxy{Mode: "direct"}, DNS: plan.Resolver{Mode: "system"}}
	spec := plan.Spec{Name: "job {{status}}", Action: plan.Action{Type: "http", Network: &route, Request: &plan.Request{URL: "https://sample.invalid/retry"}}, Policy: plan.Policy{Retries: 1, Backoff: 1}}
	inspect, err := e.Inspect(spec)
	if err != nil || len(inspect.Notifications) != 2 || inspect.Notifications[0].Network != route || inspect.Notifications[1].Network != global || calls.Load() != 0 {
		t.Fatal("preflight", err)
	}
	task := save(t, e, spec)
	id, err := e.Run(task.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("no push")
	}
	rec := waitRun(t, e, id, "success")
	if rec.Attempts != 2 || rec.Notifications == nil || rec.Notifications.Deliveries[0].State != "queued" {
		t.Fatal(rec)
	}
	rec.Notifications.Deliveries[0].State = "tampered"
	other := emit("offline")
	other.Notify = &plan.Notify{Mode: "off"}
	x := save(t, e, other)
	otherID, err := e.Run(x.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := waitRun(t, e, otherID, "success"); got.Notifications != nil {
		t.Fatal("disable override")
	}
	close(gate)
	rec = deliveryDone(t, e, id, 2)
	if rec.Status != "success" || rec.Notifications.Deliveries[0].State != "sent" || rec.Notifications.Deliveries[1].State != "failed" || rec.Notifications.Deliveries[1].Name != "Global channel" || calls.Load() != 2 || actions.Load() != 3 {
		t.Fatal(rec)
	}
	for range 2 {
		a := <-requests
		if a.message.Title != "job {{status}} 成功" || a.message.Message != id+" 2 0" || strings.Contains(a.message.Message, marker) {
			t.Fatal(a.message)
		}
		if a.channel.ID == "global" && a.channel.Network != global || a.channel.ID == "task" && (a.channel.Network != route || a.channel.Credential != "only-a-local-fixture") {
			t.Fatal("notification route")
		}
	}
	spec.Action.Request.URL = "https://sample.invalid/fail"
	spec.Policy = plan.Policy{}
	spec.Notify = &plan.Notify{Mode: "custom", On: []string{"failure"}, Channels: []string{"task"}}
	fail := save(t, e, spec)
	failID, err := e.Run(fail.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := deliveryDone(t, e, failID, 1); got.Status != "failed" || got.Notifications.Deliveries[0].State != "sent" {
		t.Fatal(got)
	}
	if request := <-requests; strings.Contains(request.message.Message, marker) || request.message.Status != "failed" {
		t.Fatal("error details sent")
	}
	if result, err := e.TestPush(context.Background(), TestPushInput{Channel: saved.Channels[0], TaskID: task.ID}); err != nil || result.HTTP != 201 {
		t.Fatal(result, err)
	}
	snapshot := e.Snapshot()
	if len(snapshot.Runs) != 3 {
		t.Fatal("test push ran task")
	}
	saved.Notify = nil
	saved.Channels = nil
	if _, err := e.SetSettings(saved); err == nil {
		t.Fatal("removed referenced channel")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(path, "state.json"))
	if strings.Contains(string(raw), "only-a-local-fixture") {
		t.Fatal("channel secrets persisted")
	}
	next, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	rec, err = next.Record(id)
	if err != nil || rec.Notifications == nil || rec.Notifications.Deliveries[0].State != "sent" || rec.Notifications.Deliveries[1].State != "failed" {
		t.Fatal("lost result", err)
	}
	encoded, _ := json.Marshal(next.Snapshot())
	if strings.Contains(string(encoded), "only-a-local-fixture") {
		t.Fatal("channel credentials in status")
	}
}

func TestPendingNoticeStop(t *testing.T) {
	path := dir(t)
	blocked := make(chan struct{}, 2)
	p := observePusher{fake: func(context.Context, plan.Action) (run.Result, error) { return run.Result{}, nil }, send: func(ctx context.Context, c plan.Channel, n run.Notification) (int, error) {
		blocked <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	}}
	e, err := startEngine(path, Limits{Workers: 1}, p)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, err = e.SetSettings(Settings{Notify: &plan.Notify{Mode: "custom", Channels: []string{"task"}, On: []string{"success"}}, Channels: []plan.Channel{{ID: "task", Name: "notify", Type: "webhook", URL: "https://sample.invalid/post"}}})
	if err != nil {
		t.Fatal(err)
	}
	spec := save(t, e, emit("first"))
	id, err := e.Run(spec.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	rec, _ := next.Record(id)
	if rec.Notifications == nil || rec.Notifications.Deliveries[0].State != "interrupted" || rec.Status != "success" {
		t.Fatal("shutdown", rec)
	}
}
