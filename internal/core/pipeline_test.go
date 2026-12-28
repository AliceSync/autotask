package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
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

	"autotask/internal/plan"
	"autotask/internal/run"
)

func TestHTTPDownloadEventPipeline(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 216000)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	value := "demo+v1&build=5"
	gate, release := context.WithCancel(context.Background())
	var notified atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"data":{"items":[{"version":"%s"}]}}`, value)
		case "/download":
			if r.URL.Query().Get("version") != value {
				t.Error("bad handoff query")
			}
			w.Header().Set("ETag", `"R1"`)
			if r.Header.Get("Range") == "bytes=0-1048575" {
				select {
				case <-gate.Done():
				case <-r.Context().Done():
					return
				}
			}
			http.ServeContent(w, r, "test", time.Time{}, bytes.NewReader(data))
		case "/done":
			b, _ := io.ReadAll(r.Body)
			notified.Store(string(b) == sum && r.Method == "POST")
			w.WriteHeader(201)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	defer release()
	path := dir(t)
	e, err := Open(path, Options{Limits: Limits{Workers: 3, Downloads: 2, Connections: 2}, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	save(t, e, plan.Spec{Name: "result", Enabled: true, Trigger: plan.Trigger{Type: "event", Event: "file.done"},
		Action: plan.Action{Type: "http", Request: &plan.Request{Method: "POST", URL: srv.URL + "/done", Body: "{{event_data}}"}}})
	asset := fileTask("asset")
	asset.Enabled = true
	asset.Trigger = plan.Trigger{Type: "event", Event: "version.found"}
	asset.Action.Request.URL = srv.URL + "/download?version={{url:event_data}}"
	asset.Action.Output.ChunkMB = 1
	asset.Action.Output.Connections = 3
	asset.Policy = plan.Policy{SuccessEvent: "file.done", SuccessData: "sha256"}
	save(t, e, asset)
	source := plan.Spec{Name: "source", Action: plan.Action{Type: "http", Request: &plan.Request{URL: srv.URL + "/latest"}},
		Policy: plan.Policy{SuccessEvent: "version.found", SuccessData: "json", JSONPointer: "/data/items/0/version"}}
	id := submit(t, e, source)
	waitRun(t, e, id, "success")
	waitFor(t, func() bool {
		v := e.Snapshot()
		if len(v.Runs) != 2 {
			return false
		}
		tr := v.Runs[0].Result.Transfer
		return tr != nil && tr.Mode == "parts" && tr.Completed >= 1 && v.Downloading == 1 && v.Connections > 0
	})
	pending := e.Snapshot().Runs[0]
	live, _ := e.Record(pending.ID)
	if live.Result.Transfer.Received < 1 || live.ParentID != id {
		t.Fatal("live transfer not reported")
	}
	release()
	file := waitRun(t, e, pending.ID, "success")
	if err = e.Verify(context.Background(), file.ID); err != nil {
		t.Fatal(err)
	}
	if file.Result.SHA256 != sum || file.Result.Transfer.Completed != 3 {
		t.Fatal("wrong file")
	}
	waitFor(t, func() bool { v := e.Snapshot(); return len(v.Runs) == 3 && v.Runs[0].Status == "success" })
	end := e.Snapshot().Runs[0]
	if !notified.Load() || end.ParentID != file.ID || end.RootID != id {
		t.Fatal("chain did not complete")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(path, "state.json"))
	if err != nil || bytes.Contains(raw, []byte("demo+v1")) {
		t.Fatal("ephemeral JSON payload was persisted")
	}
	again, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	recovered, _ := again.Record(file.ID)
	if recovered.Result.Transfer == nil || recovered.Result.Transfer.Received != int64(len(data)) {
		t.Fatal("lost transfer status")
	}
}

func TestBackupKeyAndRetry(t *testing.T) {
	preset := plan.SigningProfiles()["api"]
	preset.ClockPath, preset.ClockPointer, preset.ClockUnit = "time", "/timestamp", "s"
	var attempts atomic.Int32
	var first atomic.Value
	key := rand.Text()
	var unique atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/time" {
			io.WriteString(w, `{"timestamp":2222}`)
			return
		}
		n := attempts.Add(1)
		nonce := r.Header.Get("X-Nonce")
		if n == 1 {
			first.Store(nonce)
			w.WriteHeader(503)
			return
		}
		unique.Store(nonce != "" && nonce != first.Load().(string))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(bytes.Repeat([]byte{0x79}, 97))
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	path := dir(t)
	e, err := startEngine(path, Limits{Workers: 1}, run.Runner{AllowPrivate: true, Roots: roots, Archives: filepath.Join(path, "archives")})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	spec := plan.Spec{Name: "encrypted", Enabled: true, Trigger: plan.Trigger{Type: "interval", Every: 1800},
		Action: plan.Action{Type: "http", Request: &plan.Request{URL: srv.URL + "/api/backup"}, Auth: &plan.Auth{Type: "hmac", Signing: &preset, SecretRef: "{{secret.BW}}"}, Output: &plan.Output{Type: "archive", MinBytes: 29}},
		Policy: plan.Policy{Retries: 1, Backoff: 1}}
	if _, err = e.Save("", 0, spec); err == nil {
		t.Fatal("missing key")
	}
	if err = e.PutSecret("BW", key); err != nil {
		t.Fatal(err)
	}
	check, err := e.Inspect(spec)
	if err != nil || check.Action.Auth.Value == key || attempts.Load() > 0 {
		t.Fatal("unsafe inspection")
	}
	task := save(t, e, spec)
	if e.DeleteSecret("BW") == nil {
		t.Fatal("deleted referenced active secret")
	}
	id, err := e.Run(task.ID, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, e, id, "success")
	if err = e.Verify(context.Background(), got.ID); err != nil {
		t.Fatal(err)
	}
	if !unique.Load() || got.Attempts != 2 || !strings.HasPrefix(got.Result.File, "archives/"+task.ID+"/") {
		t.Fatal("invalid retry")
	}
	for _, v := range []any{task, got, check, e.Snapshot()} {
		raw, _ := json.Marshal(v)
		if bytes.Contains(raw, []byte(key)) || bytes.Contains(raw, []byte(first.Load().(string))) {
			t.Fatal("leaked credential")
		}
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"state.json", "execution.journal"} {
		data, err := os.ReadFile(filepath.Join(path, name))
		if err != nil || bytes.Contains(data, []byte(key)) {
			t.Fatal("credential on disk")
		}
	}
	again, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	view := again.Snapshot()
	if view.Tasks[0].Blocked == "" || view.Tasks[0].Next == nil || time.Until(*view.Tasks[0].Next) < time.Minute {
		t.Fatal("local backup not blocked under default network policy")
	}
}

func TestResumeAcrossEngineRestarts(t *testing.T) {
	raw := bytes.Repeat([]byte("demo-test-file-fixture"), 160000)
	for _, mode := range []string{"resume", "clear", "delete"} {
		t.Run(mode, func(t *testing.T) {
			var restarted atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !restarted.Load() && r.Header.Get("Range") != "bytes=0-0" && r.Header.Get("Range") != "bytes=0-1048575" {
					<-r.Context().Done()
					return
				}
				w.Header().Set("ETag", `"rev1"`)
				http.ServeContent(w, r, "test.bin", time.Time{}, bytes.NewReader(raw))
			}))
			defer srv.Close()
			path := dir(t)
			e, err := Open(path, Options{Limits: Limits{Workers: 2}, AllowPrivate: true})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			spec := fileTask("resume")
			r := spec.Action.Output
			spec.Action.Request.URL = srv.URL
			r.Connections = 2
			r.Resume = true
			r.ChunkMB = 1
			r.SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
			task := save(t, e, spec)
			id, err := e.Run(task.ID, task.Revision, nil)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				state, _ := e.Record(id)
				return state.Result.Transfer != nil && state.Result.Transfer.Completed == 1
			})
			if err = e.ClearCheckpoint(task.ID, task.Revision); err != ErrBusy {
				t.Fatal("cleared active job")
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			restarted.Store(true)
			e, err = Open(path, Options{AllowPrivate: true})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			state := e.Snapshot()
			if !state.Tasks[0].Checkpoint || state.Runs[0].Status != "cancelled" {
				t.Fatal("missing checkpoint after shutdown")
			}
			if err = e.ClearCheckpoint(task.ID, task.Revision+1); err != ErrConflict {
				t.Fatal("stale change")
			}
			if mode == "delete" {
				if err = e.Delete(task.ID, task.Revision); err != nil {
					t.Fatal(err)
				}
				files, e := os.ReadDir(filepath.Join(path, "downloads"))
				if e != nil || len(files) != 0 {
					t.Fatal("left cache on delete")
				}
				return
			}
			wantReused := 1
			if mode == "clear" {
				if err = e.ClearCheckpoint(task.ID, task.Revision); err != nil {
					t.Fatal(err)
				}
				wantReused = 0
			}
			id, err = e.Run(task.ID, task.Revision, nil)
			if err != nil {
				t.Fatal(err)
			}
			v := waitRun(t, e, id, "success")
			if v.Result.Transfer.Reused != wantReused || v.Result.SHA256 != r.SHA256 || e.Snapshot().Tasks[0].Checkpoint {
				t.Fatal(v.Result.Transfer)
			}
			if err = e.Verify(context.Background(), id); err != nil {
				t.Fatal(err)
			}
		})
	}
}
