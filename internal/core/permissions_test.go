package core

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

func setPermission(t *testing.T, e *Engine, key string, enabled bool) Permissions {
	t.Helper()
	before := e.Snapshot()
	p, err := e.SetPermission(key, enabled, before.Capabilities.Revision)
	after := e.Snapshot()
	if err != nil || p.Revision != before.Capabilities.Revision+1 || after.Capabilities != p ||
		after.Settings.Revision != before.Settings.Revision || after.Limits != before.Limits {
		t.Fatalf("permission %s changed: %+v (%v)", key, p, err)
	}
	return p
}

func localAction() plan.Spec {
	return plan.Spec{Name: "local fixture", Action: plan.Action{Type: "command", Program: &plan.Program{Path: "/bin/echo", Args: []string{"fixture"}, LogOutput: true}}}
}

func TestPermissionLifecycle(t *testing.T) {
	path := dir(t)
	e, err := Open(path, Options{AllowLocalProxy: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	first := e.Snapshot().Capabilities
	if first.Exec || first.Private || !first.LocalProxy || first.Revision != 0 || first.UTLSBuilt != run.HasUTLS {
		t.Fatal(first)
	}
	task := save(t, e, localAction())
	if got := e.Snapshot().Tasks[0].BlockedPermission; got != "exec" {
		t.Fatal("wrong shortcut", got)
	}
	if _, err := e.Run(task.ID, 1, nil); err == nil {
		t.Fatal("program ran without permission")
	}
	if _, err := e.SetPermission("other", true, 0); err == nil {
		t.Fatal("unknown permission")
	}
	if _, err := e.SetPermission("exec", true, 5); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if got, err := e.Inspect(task.Spec); err != nil || !strings.Contains(strings.Join(got.Warnings, " "), "本机执行") {
		t.Fatal(err, got.Warnings)
	}
	if p := setPermission(t, e, "exec", true); !p.Exec {
		t.Fatal(p)
	}
	if got, err := e.Inspect(task.Spec); err != nil || strings.Contains(strings.Join(got.Warnings, " "), "本机执行已关闭") {
		t.Fatal(err, got.Warnings)
	}
	id, err := e.Run(task.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec := waitRun(t, e, id, "success"); strings.TrimSpace(rec.Result.Output) != "fixture" {
		t.Fatal(rec.Result)
	}
	if p := setPermission(t, e, "exec", false); p.Exec || !p.LocalProxy || p.Private {
		t.Fatal(p)
	}
	if _, err := e.Run(task.ID, 1, nil); err == nil {
		t.Fatal("revoked permission ignored")
	}
	setPermission(t, e, "private", true)
	if run.HasUTLS {
		if p := setPermission(t, e, "utls", false); p.UTLS || !p.UTLSBuilt {
			t.Fatal(p)
		}
	} else if _, err = e.SetPermission("utls", true, 3); err == nil {
		t.Fatal("standard build claimed uTLS")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := Open(path, Options{AllowExec: true})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	p := next.Snapshot().Capabilities
	if p.Exec || !p.Private || p.LocalProxy || p.UTLS || p.Revision < 3 || next.Snapshot().Tasks[0].Blocked == "" {
		t.Fatal("wrong startup precedence", p)
	}
	if run.HasUTLS && !setPermission(t, next, "utls", true).UTLS {
		t.Fatal("re-enable")
	}
}

func TestPermissionCancelWhileQueuedAndRunning(t *testing.T) {
	var starts atomic.Int32
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if a.Program == nil {
			return run.Result{}, nil
		}
		starts.Add(1)
		<-ctx.Done()
		return run.Result{}, ctx.Err()
	})
	first := submit(t, e, localAction())
	waitFor(t, func() bool { return starts.Load() == 1 })
	queued := submit(t, e, localAction())
	next := submit(t, e, emit("next"))
	setPermission(t, e, "exec", false)
	for _, id := range []string{first, queued} {
		rec := waitRun(t, e, id, "cancelled")
		if rec.Error != errRevoked.Error() || id == queued && rec.Attempts != 0 {
			t.Fatal(rec)
		}
	}
	waitRun(t, e, next, "success")
	if starts.Load() != 1 {
		t.Fatal("revoked queued program started")
	}
	setPermission(t, e, "exec", true)
	if starts.Load() != 1 {
		t.Fatal("replayed cancelled run")
	}
}

func TestPermissionRetryAndSchedule(t *testing.T) {
	var ran atomic.Int32
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		ran.Add(1)
		return run.Result{}, errors.New("fixed failure")
	})
	task := localAction()
	task.Policy = plan.Policy{Retries: 2, Backoff: 30}
	task.Enabled = true
	task.Trigger = plan.Trigger{Type: "event", Event: "local.fire"}
	save(t, e, task)
	fire := func(want int) string {
		d, err := e.Fire(plan.Event{Name: "local.fire"})
		if err != nil || d.Queued != want || d.Skipped != 1-want {
			t.Fatal(err, d)
		}
		if want == 1 {
			return d.IDs[0]
		}
		return ""
	}
	prev := fire(1)
	waitRun(t, e, prev, "retrying")
	setPermission(t, e, "exec", false)
	waitRun(t, e, prev, "cancelled")
	fire(0)
	setPermission(t, e, "exec", true)
	now := fire(1)
	waitRun(t, e, now, "retrying")
	setPermission(t, e, "exec", false)
	waitRun(t, e, now, "cancelled")
	if ran.Load() != 2 {
		t.Fatal(ran.Load())
	}
}

func TestPermissionStorageAndStaleEdit(t *testing.T) {
	path := dir(t)
	e, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.mu.Lock()
	e.db.path = filepath.Join(path, "missing-parent")
	e.mu.Unlock()
	_, err = e.SetPermission("exec", true, 0)
	e.mu.Lock()
	e.db.path = path
	e.mu.Unlock()
	if !errors.Is(err, ErrStorage) || e.Snapshot().Capabilities.Exec {
		t.Fatalf("failed commit affected permission: %v", err)
	}
	results := make(chan error, 2)
	for _, name := range []string{"exec", "localProxy"} {
		go func() { _, err := e.SetPermission(name, true, 0); results <- err }()
	}
	x, y := <-results, <-results
	if x != nil && y != nil || x == nil && y == nil || !errors.Is(errors.Join(x, y), ErrConflict) {
		t.Fatal(x, y)
	}
	if c := e.Snapshot().Capabilities; c.Exec == c.LocalProxy || c.Revision != 1 {
		t.Fatal(c)
	}
}

func TestLivePrivateAndProxyAccess(t *testing.T) {
	var attempts, posts atomic.Int32
	stop := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if r.Method == "POST" {
			posts.Add(1)
		} else if attempts.Add(1) > 1 {
			w.WriteHeader(204)
			return
		}
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	defer srv.Close()
	defer close(stop)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	e, err := startEngine(dir(t), Limits{}, run.Runner{Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task := save(t, e, plan.Spec{Name: "local endpoint", Action: plan.Action{Type: "http", Request: &plan.Request{URL: srv.URL}}})
	setPermission(t, e, "localProxy", true)
	if _, err = e.Run(task.ID, task.Revision, nil); err == nil {
		t.Fatal("proxy exception leaked to a regular request")
	}
	test := TestPushInput{Channel: plan.Channel{Type: "webhook", Name: "local", ID: "local", URL: srv.URL}}
	if d, err := e.TestPush(t.Context(), test); err != nil || d.State != "failed" || posts.Load() != 0 {
		t.Fatal(err, d)
	}
	setPermission(t, e, "private", true)
	id, err := e.Run(task.ID, task.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan Delivery, 1)
	go func() { d, _ := e.TestPush(t.Context(), test); result <- d }()
	waitFor(t, func() bool { return attempts.Load() == 1 && posts.Load() == 1 })
	setPermission(t, e, "private", false)
	if r := waitRun(t, e, id, "cancelled"); r.Error != errRevoked.Error() {
		t.Fatal(r)
	}
	select {
	case d := <-result:
		if d.State != "interrupted" || d.Error != errRevoked.Error() {
			t.Fatal(d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active push did not stop")
	}
	setPermission(t, e, "private", true)
	id, err = e.Run(task.ID, task.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, id, "success")
	if attempts.Load() != 2 || posts.Load() != 1 {
		t.Fatal(attempts.Load(), posts.Load())
	}
}

func TestScopedNetworkGrants(t *testing.T) {
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(context.Canceled)
	var scope accessScope
	old := scope
	scope.apply(plan.Capabilities{Private: true})
	defer scope.apply(plan.Capabilities{})
	if r := old.bind(run.Runner{}, ctx, stop).(run.Runner); r.AllowPrivate || r.AllowLocalProxy {
		t.Fatal("new grant inherited by old work")
	}
	admitted := scope
	r := scope.bind(run.Runner{}, ctx, stop).(run.Runner)
	if !r.AuthorizeLocal(true) {
		t.Fatal("proxy denied")
	}
	scope.apply(plan.Capabilities{LocalProxy: true})
	if ctx.Err() != nil || !r.AuthorizeLocal(true) {
		t.Fatal("allowed proxy cancelled")
	}
	scope.apply(plan.Capabilities{Private: true})
	if admitted.private.live() || !admitted.proxy.live() || r.AuthorizeLocal(false) || !errors.Is(context.Cause(ctx), errRevoked) {
		t.Fatal("revoked private permission resurrected")
	}
	active, cancel := context.WithCancelCause(t.Context())
	defer cancel(context.Canceled)
	next := scope.bind(run.Runner{}, active, cancel).(run.Runner)
	if !next.AuthorizeLocal(false) {
		t.Fatal("new job denied")
	}
	fresh, finish := context.WithCancelCause(t.Context())
	defer finish(context.Canceled)
	scope.bind(run.Runner{}, fresh, finish)
	scope.apply(plan.Capabilities{})
	waitFor(t, func() bool { return errors.Is(context.Cause(active), errRevoked) })
	if fresh.Err() != nil {
		t.Fatal("unrelated job cancelled")
	}
}

func TestBrowserTLSRevoke(t *testing.T) {
	e := engine(t, func(ctx context.Context, _ plan.Action) (run.Result, error) {
		<-ctx.Done()
		return run.Result{}, ctx.Err()
	})
	spec := versionSpec()
	spec.Action.Request.TLS = "chrome"
	id := submit(t, e, spec)
	waitRun(t, e, id, "running")
	setPermission(t, e, "utls", false)
	waitRun(t, e, id, "cancelled")
	if row := e.Snapshot().Tasks[0]; row.Blocked == "" || row.BlockedPermission != "utls" {
		t.Fatal("inactive profile not blocked")
	}
	setPermission(t, e, "utls", true)
	if e.Snapshot().Tasks[0].Blocked != "" {
		t.Fatal("profile still blocked")
	}
}

func TestPermissionShortcut(t *testing.T) {
	e, err := Open(dir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, tc := range []struct {
		name, target, proxy, want string
	}{
		{"public via loopback", "https://example.invalid", "http://127.0.0.1:3128", "localProxy"},
		{"private proxy", "https://example.invalid", "http://192.168.1.44:3128", "private"},
		{"local target", "https://localhost/", "", "private"},
		{"private target and loopback", "https://10.0.0.1/", "http://127.0.0.1:3128", "private"},
		{"special address", "https://169.254.1.11/", "", ""},
		{"missing secret", "https://example.invalid/", "", ""},
	} {
		a := plan.Action{Type: "http", Request: &plan.Request{URL: tc.target}}
		if tc.name == "missing secret" {
			a.Request.Headers = []plan.Header{{Name: "Authorization", Value: "Bearer {{secret.MISSING}}"}}
		}
		if tc.proxy != "" {
			a.Network = &plan.Network{Proxy: plan.Proxy{Mode: "custom", URL: tc.proxy}}
		}
		save(t, e, plan.Spec{Name: tc.name, Action: a})
		for _, item := range e.Snapshot().Tasks {
			if item.Name == tc.name && (item.Blocked == "" || item.BlockedPermission != tc.want) {
				t.Errorf("%s: %q (%q), want %q", tc.name, item.BlockedPermission, item.Blocked, tc.want)
			}
		}
	}
	if p := e.Snapshot().Capabilities; p.Revision != 0 || p.Private || p.Exec || p.LocalProxy {
		t.Fatal("hints changed permissions", p)
	}
}
