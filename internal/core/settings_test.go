package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"autotask/internal/plan"
	"autotask/internal/run"
)

func TestNetworkSnapshot(t *testing.T) {
	const cred = "proxy:test-pass"
	blocked := make(chan struct{})
	observed := make(chan plan.Network, 5)
	path := dir(t)
	e, err := startEngine(path, Limits{Workers: 1}, fake(func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Network == nil {
			select {
			case <-blocked:
			case <-ctx.Done():
			}
		}
		if a.Network != nil {
			observed <- *a.Network
		}
		return run.Result{}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	proxy := plan.Proxy{Mode: "custom", URL: "https://proxy.invalid", SecretRef: "{{secret.PASS}}"}
	dns := plan.Resolver{Mode: "doh", URL: "https://doh.invalid/dns-query"}
	in := Settings{Network: plan.Network{Proxy: proxy, DNS: dns}}
	if _, err := e.SetSettings(in); err == nil {
		t.Fatal("missing credential")
	}
	if err := e.PutSecret("PASS", cred); err != nil {
		t.Fatal(err)
	}
	first, err := e.SetSettings(in)
	if err != nil || first.Revision != 1 || e.DeleteSecret("PASS") == nil {
		t.Fatal(err)
	}
	if _, err := e.SetSettings(in); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	spec := plan.Spec{Name: "default", Action: plan.Action{Type: "http", Request: &plan.Request{URL: "https://origin.invalid"}}}
	x := save(t, e, spec)
	inspect, err := e.Inspect(spec)
	if err != nil || inspect.Route == nil || inspect.Route.Proxy != proxy || inspect.Route.DNS != dns {
		t.Fatal(inspect.Route, err)
	}
	blocker := save(t, e, emit("wait"))
	if _, err := e.Run(blocker.ID, 1, nil); err != nil {
		t.Fatal(err)
	}
	id, err := e.Run(x.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	first.Network.Proxy = plan.Proxy{Mode: "direct"}
	if _, err := e.SetSettings(first); err != nil {
		t.Fatal(err)
	}
	if err := e.PutSecret("PASS", "new:credential"); err != nil {
		t.Fatal(err)
	}
	close(blocked)
	waitRun(t, e, id, "success")
	got := <-observed
	if got.Proxy.Credential != cred || got.DNS != dns {
		t.Fatal("queued request lost network")
	}
	for _, obj := range []any{got, inspect, e.Snapshot()} {
		b, _ := json.Marshal(obj)
		if strings.Contains(string(b), cred) {
			t.Fatal("credential leaked")
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	saved := next.Snapshot().Settings
	if saved.Revision != 2 || saved.Network.DNS != dns || saved.Network.Proxy.Mode != "direct" {
		t.Fatal(saved)
	}
	spec.Action.Network = &plan.Network{Proxy: proxy, DNS: plan.Resolver{Mode: "system"}}
	inspect, err = next.Inspect(spec)
	if err != nil || inspect.Route.Proxy != proxy || inspect.Route.DNS.Mode != "system" {
		t.Fatal(inspect, err)
	}
}

// Exercise the scheduler with a mock executor. A local program can expressly
// inherit a route, but omission leaves the program environment alone.
func TestProgramAndNoticeNetworks(t *testing.T) {
	const before = "abc:only-the-original-run"
	seen := make(chan plan.Action, 8)
	posted := make(chan plan.Channel, 8)
	gate := make(chan struct{})
	f := observePusher{
		fake: func(ctx context.Context, a plan.Action) (run.Result, error) {
			seen <- a
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return run.Result{}, nil
		},
		send: func(ctx context.Context, c plan.Channel, n run.Notification) (int, error) {
			posted <- c
			return 200, nil
		},
	}
	e, err := startEngine(dir(t), Limits{Workers: 1}, f)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.PutSecret("ROUTE", before); err != nil {
		t.Fatal(err)
	}
	base := plan.Network{Proxy: plan.Proxy{Mode: "custom", URL: "https://proxy.invalid", SecretRef: "{{secret.ROUTE}}"}, DNS: plan.Resolver{Mode: "doh", URL: "https://resolver.invalid/dns-query"}}
	v, err := e.SetSettings(Settings{Network: base, Notify: &plan.Notify{Mode: "custom", Channels: []string{"notify"}, On: []string{"success"}}, Channels: []plan.Channel{{ID: "notify", Name: "original", Type: "webhook", URL: "https://notify.invalid/"}}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i, route := range []*plan.Network{nil, {}, {Proxy: plan.Proxy{Mode: "direct"}}, {DNS: plan.Resolver{Mode: "system"}}} {
		s := plan.Spec{Name: "program", Action: plan.Action{Type: "command", Program: &plan.Program{Path: "/unused"}, Network: route}}
		if i == 3 {
			s.Action.Type = "script"
			s.Action.Program = &plan.Program{Path: "/bin/sh", Script: "true"}
		}
		p, err := e.Inspect(s)
		if err != nil || len(p.Notifications) != 1 || (p.Route == nil) != (i == 0) {
			t.Fatal(i, p, err)
		}
		if i == 0 && p.Notifications[0].Network != base || i != 0 && p.Notifications[0].Network != *p.Route {
			t.Fatal("preflight path", i)
		}
		if strings.Contains(strings.Join(p.Warnings, " "), before) {
			t.Fatal("credential in diagnostics")
		}
		ids = append(ids, submit(t, e, s))
	}
	v.Network = plan.Network{}
	v.Channels[0].Name = "changed"
	v.Channels[0].URL = "https://new.invalid/"
	if _, err = e.SetSettings(v); err != nil {
		t.Fatal(err)
	}
	if err = e.PutSecret("ROUTE", "xy:new-version"); err != nil {
		t.Fatal(err)
	}
	close(gate)
	for _, id := range ids {
		r := deliveryDone(t, e, id, 1)
		if r.Status != "success" || r.Notifications.Deliveries[0].Name != "original" {
			t.Fatal(r)
		}
	}
	paths := map[string]int{}
	for i := range ids {
		a, c := <-seen, <-posted
		if c.Endpoint != "https://notify.invalid/" || c.Network.Proxy.Mode == "custom" && c.Network.Proxy.Credential != before {
			t.Fatal("channel snapshot")
		}
		paths[c.Network.Proxy.Mode+"/"+c.Network.DNS.Mode]++
		if i == 0 {
			if a.Network != nil {
				t.Error("program opted in without a network object")
			}
			continue
		}
		if a.Network == nil || a.Network.Proxy.Mode == "custom" && a.Network.Proxy.Credential != before {
			t.Fatal("program snapshot", i)
		}
		if (a.Network.Proxy.Mode == "direct") != (i == 2) || (a.Network.DNS.Mode == "system") != (i == 3) {
			t.Fatalf("wrong program route %d", i)
		}
	}
	if paths["custom/doh"] != 2 || paths["direct/doh"] != 1 || paths["custom/system"] != 1 {
		t.Fatal(paths)
	}
}
