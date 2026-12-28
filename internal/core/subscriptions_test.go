package core

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/entries"
	"autotask/internal/plan"
	"autotask/internal/run"
)

func subscription(url string) plan.Spec {
	return plan.Spec{Name: "订阅", Action: plan.Action{Type: "http", Request: &plan.Request{URL: url}, Processor: &plan.Processor{Type: "feed"}, Output: &plan.Output{Type: "inbox", FirstLimit: 1}}}
}
func pollOnce(t *testing.T, e *Engine, task plan.Task, want string, added int) Record {
	t.Helper()
	id, err := e.Run(task.ID, task.Revision, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := waitRun(t, e, id, want)
	if rec.Result.Poll != nil || rec.Result.Payload != "" || rec.Result.Output != "" {
		t.Fatal("ephemeral entry content in record")
	}
	stats := rec.Result.Subscription
	if added >= 0 && (stats == nil || stats.Added != added) {
		t.Fatalf("expected %d added, got %+v", added, rec)
	}
	return rec
}

func assertProtected(t *testing.T, path string) {
	t.Helper()
	for _, file := range []string{"state.json", journalName} {
		raw, err := os.ReadFile(filepath.Join(path, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"PrivateEntry", "private-tag", "api-key-secret", "unique-guid"} {
			if bytes.Contains(raw, []byte(private)) {
				t.Errorf("plaintext in %s", file)
			}
		}
	}
}
func cloneCrash(t *testing.T, src string) string {
	t.Helper()
	dst := dir(t)
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"state.json", journalName, "vault.key"} {
		raw, err := os.ReadFile(filepath.Join(src, file))
		if err != nil {
			t.Fatal(err)
		}
		if file == journalName {
			raw = append(raw, "partial frame"...)
		}
		if err = os.WriteFile(filepath.Join(dst, file), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

func TestSubscriptionRoundTripAndJournal(t *testing.T) {
	const date = "Thu, 01 Jan 2026 00:00:00 GMT"
	var phase atomic.Int32
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/feed" {
			t.Error("unexpected automatic fetch")
			http.NotFound(w, r)
			return
		}
		step := phase.Load()
		key := "api-key-secret"
		if step == 5 {
			key += "-rotated"
		}
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("bearer authorization")
		}
		tag := r.Header.Get("If-None-Match")
		mod := r.Header.Get("If-Modified-Since")
		if step == 0 || step == 5 || step == 6 {
			if tag != "" || mod != "" {
				t.Error("validator for other request")
			}
		} else if tag != `W/"private-tag"` || mod != date {
			t.Errorf("lost validator %q %q", tag, mod)
		}
		if step == 1 || step == 6 {
			w.WriteHeader(304)
			return
		}
		w.Header().Set("Last-Modified", date)
		w.Header().Set("ETag", `W/"private-tag"`)
		if step == 2 {
			w.Header().Set("ETag", `"bad"`)
			io.WriteString(w, "<rss><channel><item>")
			return
		}
		io.WriteString(w, "<rss><channel>")
		for _, i := range [][]int{{1, 2, 3, 2}, nil, nil, {2, 4, 3, 1}, {1, 2, 3, 4}, {4, 3, 1, 2}}[step] {
			fmt.Fprintf(w, `<item><guid>unique-guid-%d</guid><title>PrivateEntry %d</title><description>详情</description><link>/entry/%d</link><enclosure url="/ignore" /></item>`, i, i, i)
		}
		io.WriteString(w, "</channel></rss>")
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	open := func(dir string) *Engine {
		e, err := startEngine(dir, Limits{Workers: 2}, run.Runner{Roots: roots, AllowPrivate: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		return e
	}
	path := dir(t)
	e := open(path)
	if err := e.PutSecret("API", "api-key-secret"); err != nil {
		t.Fatal(err)
	}
	s := subscription(srv.URL + "/feed")
	s.Action.Auth = &plan.Auth{Type: "bearer", SecretRef: "{{secret.API}}"}
	s.Policy = plan.Policy{SuccessEvent: "items.new", SuccessData: "items"}
	if _, err := e.Save("", 0, s); err == nil {
		t.Fatal("allowed disclosure of authenticated content")
	}
	s.Policy.SuccessData = "count"
	child := emit("new.seen")
	child.Trigger = plan.Trigger{Type: "event", Event: "items.new"}
	child.Enabled = true
	save(t, e, child)
	task := save(t, e, s)
	first := pollOnce(t, e, task, "success", 1)
	waitFor(t, func() bool { v := e.Snapshot(); return len(v.Runs) == 2 && v.Runs[0].Status == "success" })
	if stats := first.Result.Subscription; stats.Matched != 3 || stats.Duplicates != 1 || stats.Total != 4 {
		t.Fatal(stats)
	}
	state := e.Snapshot()
	if state.Inbox.Unread != 1 || state.Tasks[0].Unread != 1 || state.Tasks[0].Type != "subscription" || state.Runs[0].ParentID != first.ID || strings.Contains(encodeJSON(state), "PrivateEntry") {
		t.Fatal("bad projection")
	}
	assertProtected(t, path)
	// Restore exactly the files present while the engine was live, with
	// an incomplete final append, not the normal close() checkpoint.
	crash := cloneCrash(t, path)
	recovered := open(crash)
	phase.Store(1)
	unchanged := pollOnce(t, recovered, task, "success", 0)
	if !unchanged.Result.Subscription.Unchanged || unchanged.Result.Subscription.Format != "RSS" || len(recovered.Snapshot().Runs) != 3 {
		t.Fatal("bad replay or notification")
	}
	phase.Store(2)
	pollOnce(t, recovered, task, "failed", -1)
	phase.Store(3)
	pollOnce(t, recovered, task, "success", 1)
	waitFor(t, func() bool { v := recovered.Snapshot(); return len(v.Runs) == 6 && v.Runs[0].Status == "success" })
	phase.Store(4)
	pollOnce(t, recovered, task, "success", 0)
	if len(recovered.Snapshot().Runs) != 7 {
		t.Fatal("duplicate child job")
	}
	assertProtected(t, crash)
	page, err := recovered.Inbox(task.ID, "privateENTRY", true, 1)
	if err != nil || page.Matched != 2 || page.Items[0].Title != "PrivateEntry 4" || page.Items[1].URL != srv.URL+"/entry/1" {
		t.Fatal(page, err)
	}
	read := true
	id := page.Items[0].ID
	if err := recovered.UpdateInbox([]string{id, "missing"}, &read, false); !errors.Is(err, ErrMissing) || recovered.Snapshot().Inbox.Unread != 2 {
		t.Fatal("partial mutation")
	}
	if err := recovered.UpdateInbox([]string{id}, &read, false); err != nil {
		t.Fatal(err)
	}
	if err := recovered.Close(); err != nil {
		t.Fatal(err)
	}
	assertProtected(t, crash)
	other := open(crash)
	page, err = other.Inbox("", "", true, 1)
	if err != nil || page.Matched != 1 || page.Items[0].Title != "PrivateEntry 1" {
		t.Fatal(page, err)
	}
	if err = other.PutSecret("API", "api-key-secret-rotated"); err != nil {
		t.Fatal(err)
	}
	phase.Store(5)
	pollOnce(t, other, task, "success", 0)
	if err = other.PutSecret("API", "api-key-secret"); err != nil {
		t.Fatal(err)
	}
	phase.Store(6)
	pollOnce(t, other, task, "failed", -1)
	if calls.Load() != 7 {
		t.Fatalf("unexpected requests %d", calls.Load())
	}
	if err := other.Delete(task.ID, task.Revision); err != nil {
		t.Fatal(err)
	}
	page, _ = other.Inbox("", "", false, 1)
	if len(page.Sources) != 1 || page.Sources[0].Active || len(page.Items) != 2 {
		t.Error("lost inbox on deletion")
	}
	if err := other.UpdateInbox([]string{id}, nil, true); err != nil || other.Snapshot().Inbox.Total != 1 {
		t.Error(err)
	}
	if err := other.DeleteSecret("API"); err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(crash, "vault.key"), filepath.Join(crash, "missing.key")); err != nil {
		t.Fatal(err)
	}
	if wrong, err := Open(crash, Options{Limits: Limits{Workers: 1}}); err == nil {
		wrong.Close()
		t.Fatal("accepted missing key for inbox alone")
	}
	if _, err := os.Stat(filepath.Join(crash, "vault.key")); !os.IsNotExist(err) {
		t.Error("key regenerated")
	}
}

func sampleBatch(t *testing.T, count, offset int) run.Result {
	t.Helper()
	var raw strings.Builder
	raw.WriteString("<feed>")
	for i := range count {
		fmt.Fprintf(&raw, "<entry><id>%d</id><title>新条目 %d</title><summary>%s</summary><link href='/s/%d'/></entry>", offset+i, offset+i, strings.Repeat("x", 220), i)
	}
	raw.WriteString("</feed>")
	b, err := entries.Parse([]byte(raw.String()), "https://example.invalid/feed", plan.Processor{Type: "feed"}, plan.Output{Type: "inbox"})
	if err != nil {
		t.Fatal(err)
	}
	return run.Result{Poll: &run.Poll{Batch: b, Validators: run.Validators{Source: strings.Repeat("f", 64)}}}
}

func TestInboxLimitsAndDelivery(t *testing.T) {
	var offset atomic.Int32
	first := sampleBatch(t, 500, 0)
	large := sampleBatch(t, 500, 400)
	messages := make(chan string, 3)
	e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
		if !a.IsInbox() {
			messages <- a.Event.Data
			return run.Result{}, nil
		}
		if offset.Load() == 0 {
			return first, nil
		}
		return large, nil
	})
	s := subscription("https://example.invalid/feed")
	s.Action.Output.Baseline = true
	s.Policy = plan.Policy{SuccessEvent: "news", SuccessData: "items"}
	sub := emit("notified")
	sub.Trigger = plan.Trigger{Type: "event", Event: "news"}
	sub.Enabled = true
	sub.Action.Event.Data = "{{event_data}}"
	save(t, e, sub)
	task := save(t, e, s)
	res := pollOnce(t, e, task, "success", 0)
	if !res.Result.Subscription.Baseline || len(e.Snapshot().Runs) != 1 {
		t.Fatal("not baseline")
	}
	s.Name = "new name"
	s.Trigger = plan.Trigger{Type: "interval", Every: 3600}
	var err error
	task, err = e.Save(task.ID, task.Revision, s)
	if err != nil {
		t.Fatal(err)
	}
	offset.Store(1)
	pollOnce(t, e, task, "success", 400)
	select {
	case msg := <-messages:
		var body struct {
			Items     []entries.Item
			Total     int
			Truncated bool
		}
		if len(msg) > maxPayload || json.Unmarshal([]byte(msg), &body) != nil || !body.Truncated || body.Total != 400 || len(body.Items) < 1 || body.Items[0].Title != "新条目 500" {
			t.Fatal("payload not bounded or valid")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing downstream message")
	}
	pollOnce(t, e, task, "success", 0)
	offset.Store(0)
	pollOnce(t, e, task, "success", 132)
	page, err := e.Inbox("", "", false, 25)
	if err != nil || page.Total != 500 || page.Page != 25 || len(page.Items) != 20 || page.Items[19].Title != "新条目 867" {
		t.Fatal("page limit", page.Total, page.Page, err)
	}
	s.Action.Output.Include = "不存在"
	task, err = e.Save(task.ID, task.Revision, s)
	if err != nil {
		t.Fatal(err)
	}
	if !pollOnce(t, e, task, "success", 0).Result.Subscription.Baseline {
		t.Fatal("filter change retained cursor")
	}
}

func TestSubscriptionInFlightChanges(t *testing.T) {
	for _, mode := range []string{"rename", "source", "cancel", "storage"} {
		t.Run(mode, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			poll := sampleBatch(t, 1, 0)
			e := engine(t, func(ctx context.Context, a plan.Action) (run.Result, error) {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return poll, nil
			})
			s := subscription("https://example.invalid/feed")
			task := save(t, e, s)
			id, err := e.Run(task.ID, 1, nil)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("not started")
			}
			status := "success"
			home := e.db.path
			want := 0
			switch mode {
			case "rename", "source":
				s.Name = "edited"
				if mode == "source" {
					s.Action.Request.URL += "/other"
				} else {
					want = 1
				}
				_, err = e.Save(task.ID, 1, s)
			case "cancel":
				status = "cancelled"
				err = e.Cancel(id)
			case "storage":
				status = "failed"
				// Keep both the journal and checkpoint unavailable. Merely
				// moving the journal lets the scheduler heal before inspection.
				e.mu.Lock()
				e.db.path = filepath.Join(home, "unavailable")
				e.mu.Unlock()
				defer func() { e.mu.Lock(); e.db.path = home; e.mu.Unlock() }()
			}
			close(release)
			if err != nil {
				t.Fatal(err)
			}
			rec := waitRun(t, e, id, status)
			if e.Snapshot().Inbox.Total != want || rec.Result.Poll != nil {
				t.Fatal("stale commit")
			}
			e.mu.Lock()
			n, fault := len(e.state.Streams), e.fault
			e.db.path = home
			e.mu.Unlock()
			if n != want || fault != (mode == "storage") {
				t.Fatalf("expected %d cursors, got %d, fault=%v", want, n, fault)
			}
			if mode == "storage" {
				if rec.Result.Subscription != nil || !strings.Contains(rec.Error, ErrStorage.Error()) {
					t.Fatal("uncommitted result reported")
				}
				e.tick(time.Now())
				if e.Snapshot().Fault || e.Snapshot().Inbox.Total != 0 {
					t.Fatal("bad recovery")
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				db, got, err := openStore(home)
				if err != nil {
					t.Fatal(err)
				}
				defer db.lock.Close()
				if len(got.Streams) != 0 || len(got.Inbox) != 0 || record(got, id).Status != "failed" {
					t.Fatal("failed poll persisted")
				}
			}
		})
	}
}

func TestSubscriptionEventModes(t *testing.T) {
	db, s, err := openStore(dir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.lock.Close()
	sample := sampleBatch(t, 2, 0)
	obj := subscription("https://example.invalid/feed")
	obj.Action.Output.FirstLimit = 20
	j := &job{id: "run", task: plan.Task{ID: "source", Spec: obj}}
	for k, want := range map[string]string{"count": "2", "first_link": "https://example.invalid/s/0", "first_title": "新条目 0", "run_id": "run", "": "run"} {
		j.task.Policy.SuccessData = k
		view := s.clone()
		payload, notify := db.applyPoll(&view, j, sample.Poll, &run.Result{}, time.Now())
		if payload != want || !notify {
			t.Fatalf("%q -> %q", k, payload)
		}
	}
	j.task.Policy.SuccessData = "first_attachment"
	if _, notify := db.applyPoll(&s, j, sample.Poll, &run.Result{}, time.Now()); notify {
		t.Error("empty attachment dispatched")
	}
	sample.Poll.Items[0].Attachment = "https://example.invalid/test"
	if value, notify := db.applyPoll(&s, j, sample.Poll, &run.Result{}, time.Now()); !notify || value != sample.Poll.Items[0].Attachment {
		t.Error("missing attachment")
	}
	j.task.Policy.SuccessData = "first_link"
	sample.Poll.Items[0].URL = ""
	if _, notify := db.applyPoll(&s, j, sample.Poll, &run.Result{}, time.Now()); notify {
		t.Error("empty link dispatched")
	}
	s.Inbox[0].Content = s.Inbox[1].Content
	if db.validateInbox(s) == nil {
		t.Fatal("swapped protected records")
	}
}
