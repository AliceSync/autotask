package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"autotask/internal/core"
	"autotask/internal/plan"
)

const testHost = "127.0.0.1:7810"
const testKey = "local-test-not-a-real-key"

func server(t *testing.T) *Server {
	t.Helper()
	e, err := core.Open(filepath.Join(t.TempDir(), "app"), 2, false, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return New(e, testHost, testKey, "test")
}
func request(method, path, body, key string) *http.Request {
	r := httptest.NewRequest(method, "http://"+testHost+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:5050"
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://"+testHost)
	return r
}
func perform(t *testing.T, s *Server, r *http.Request, expect int) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != expect {
		t.Fatalf("%s %s expected %d received %d %s", r.Method, r.URL, expect, w.Code, w.Body.String())
	}
	if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Error("missing headers")
	}
	return w.Body.String()
}
func TestOriginAndAuth(t *testing.T) {
	s := server(t)
	perform(t, s, request("GET", "/api/state", "", ""), 401)
	perform(t, s, request("GET", "/api/state", "", "wrong"), 401)
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("Origin", "http://example.invalid") },
		func(r *http.Request) { r.Host = "example.invalid" },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:2" },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		r := request("POST", "/api/pause", `{"paused":true}`, testKey)
		change(r)
		perform(t, s, r, 403)
	}
	r := request("POST", "/api/pause", `{"paused":true}`, testKey)
	r.Header.Set("Content-Type", "text/plain")
	perform(t, s, r, 415)
	perform(t, s, request("POST", "/api/pause", `{"paused":true,"unexpected":1}`, testKey), 400)
	perform(t, s, request("POST", "/api/pause", `{"paused":true}{}`, testKey), 400)
	login := perform(t, s, request("POST", "/api/login", `{"token":"`+testKey+`"}`, ""), 200)
	var reply struct {
		Session string `json:"session"`
	}
	if json.Unmarshal([]byte(login), &reply) != nil || reply.Session == "" {
		t.Fatal("no session")
	}
	perform(t, s, request("GET", "/api/state", "", reply.Session), 200)
	perform(t, s, request("POST", "/api/logout", "{}", reply.Session), 200)
	perform(t, s, request("GET", "/api/state", "", reply.Session), 401)
	for range 8 {
		perform(t, s, request("POST", "/api/login", `{"token":"x"}`, ""), 401)
	}
	perform(t, s, request("POST", "/api/login", `{"token":"x"}`, ""), 429)
}
func TestLifecycle(t *testing.T) {
	s := server(t)
	call := func(method, path, body string, status int) string {
		t.Helper()
		return perform(t, s, request(method, "/api/"+path, body, testKey), status)
	}
	spec := `{"name":"事件动作","enabled":false,"trigger":{"type":"event","event":"hello"},"action":{"type":"event","event":{"name":"done","data":"{{event_data}}"}}}`
	var task plan.Task
	if err := json.Unmarshal([]byte(call("POST", "tasks", spec, 201)), &task); err != nil || task.ID == "" {
		t.Fatal(err, task)
	}
	path := "tasks/" + task.ID
	call("GET", path, "", 200)
	call("PUT", path, `{"revision":1,"spec":`+spec+"}", 200)
	call("PUT", path, `{"revision":1,"spec":`+spec+"}", 409)
	call("POST", path+"/enabled", `{"revision":2,"enabled":true}`, 200)
	exported := call("GET", path+"/export", "", 200)
	if strings.Contains(exported, `"enabled":true`) {
		t.Fatal("export enabled")
	}
	call("POST", "definition", exported, 200)
	call("PUT", "secrets/API", `{"value":"local-private-value"}`, 200)
	state := call("GET", "state", "", 200)
	if strings.Contains(state, "local-private-value") {
		t.Fatal("secret value exposed")
	}
	call("DELETE", "secrets/API", "{}", 200)
	call("POST", "preview", `{"type":"cron","cron":"0 0 * * *"}`, 200)
	call("POST", "preview", `{"type":"cron","cron":"0 0 31 2 *"}`, 400)
	call("POST", path+"/run", `{"revision":2}`, 409)
	data := call("POST", path+"/run", `{"revision":3}`, 202)
	var id struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(data), &id) != nil || id.ID == "" {
		t.Error("missing run id")
	}
	for i := 0; i < 200; i++ {
		d := call("GET", "runs/"+id.ID, "", 200)
		if strings.Contains(d, `"status":"success"`) {
			break
		}
		if i == 199 {
			t.Fatal(d)
		}
		time.Sleep(time.Millisecond * 5)
	}
	call("DELETE", path, `{"revision":3}`, 200)
	call("GET", path, "", 404)
	capture := request("POST", "/api/capture", "curl -H 'X-Example: yes' 'https://example.invalid/path'", testKey)
	capture.Header.Set("Content-Type", "text/plain; charset=UTF-8")
	if !strings.Contains(perform(t, s, capture, 200), "X-Example") {
		t.Fatal("header lost")
	}
}
func TestStatic(t *testing.T) {
	s := server(t)
	for _, path := range []string{"/", "/favicon.svg", "/app.js", "/editor.js", "/ui.js", "/style.css"} {
		b := perform(t, s, request("GET", path, "", ""), 200)
		if len(b) < 100 || strings.Contains(b, testKey) {
			t.Error(path)
		}
	}
	perform(t, s, request("GET", "/state.json", "", ""), 404)
}

func TestShippedExamples(t *testing.T) {
	s := server(t)
	call := func(path, body string, status int) string {
		return perform(t, s, request("POST", "/api/"+path, body, testKey), status)
	}
	var sender plan.Task
	for _, file := range []string{"subscribe.json", "publish.json"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "examples", file))
		if err != nil {
			t.Fatal(err)
		}
		normalized := call("definition", string(b), 200)
		var task plan.Task
		if err = json.Unmarshal([]byte(call("tasks", normalized, 201)), &task); err != nil {
			t.Fatal(err)
		}
		if task.Enabled || task.Action.Type != "event" {
			t.Fatal("unexpected example content")
		}
		if file == "subscribe.json" {
			call("tasks/"+task.ID+"/enabled", `{"revision":1,"enabled":true}`, 200)
		} else {
			sender = task
		}
	}
	call("tasks/"+sender.ID+"/run", `{"revision":1,"params":{"team":"示例分组"}}`, 202)
	for deadline := time.Now().Add(3 * time.Second); ; {
		state := s.engine.Snapshot()
		if len(state.Runs) == 2 && state.Runs[0].Status == "success" && state.Runs[1].Status == "success" && state.Runs[0].ParentID == state.Runs[1].ID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("example chain did not finish", state.Runs)
		}
		time.Sleep(5 * time.Millisecond)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "request.http"))
	if err != nil {
		t.Fatal(err)
	}
	r := request("POST", "/api/capture", string(b), testKey)
	r.Header.Set("Content-Type", "text/plain")
	if !strings.Contains(perform(t, s, r, 200), "X-Report-Format") {
		t.Fatal("missing example header")
	}
}

func TestLimitAPI(t *testing.T) {
	s := server(t)
	put := func(body string, status int) string {
		return perform(t, s, request("PUT", "/api/limits", body, testKey), status)
	}
	put(`{"workers":3,"downloads":2,"connections":0}`, 400)
	put(`{"workers":17,"downloads":2,"connections":1}`, 400)
	put(`{"workers":2,"downloads":2,"connections":1,"allowExec":true}`, 400)
	perform(t, s, request("PUT", "/api/limits", `{}`, ""), 401)
	const first = `{"revision":0,"workers":6,"downloads":3,"connections":5}`
	raw := put(first, 200)
	var v core.Limits
	if json.Unmarshal([]byte(raw), &v) != nil || v.Revision != 1 || v.Workers != 6 || v.Downloads != 3 || v.Connections != 5 {
		t.Fatal(raw)
	}
	put(first, 409)
	out := perform(t, s, request("GET", "/api/state", "", testKey), 200)
	var view core.Snapshot
	if json.Unmarshal([]byte(out), &view) != nil || view.Limits != v || view.Workers != v.Workers || view.Capabilities.Exec {
		t.Fatal("wrong limits")
	}
	perform(t, s, request("POST", "/api/runs/absent/verify", `{"file":"other"}`, testKey), 400)
	perform(t, s, request("POST", "/api/runs/absent/verify", `{}`, testKey), 404)
	perform(t, s, request("POST", "/api/runs/absent/verify", `{}`, ""), 401)
}

func TestTransferExamples(t *testing.T) {
	s := server(t)
	var upstream, downstream plan.Spec
	for _, file := range []string{"bitwarden-go-backup", "split-download", "query-version", "download-version", "archive", "feed", "json-list", "release-event"} {
		t.Run(file, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("..", "..", "examples", file+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var def struct {
				Format string    `json:"format"`
				Task   plan.Spec `json:"task"`
			}
			if err := json.Unmarshal(b, &def); err != nil || def.Task.Enabled || def.Format != "autotask/v2" || strings.Contains(string(b), `"type": "backup"`) || strings.Contains(string(b), `"type": "download"`) {
				t.Fatal("example must be a disabled task", err)
			}
			spec := perform(t, s, request("POST", "/api/definition", string(b), testKey), 200)
			var v plan.Spec
			if err := json.Unmarshal([]byte(spec), &v); err != nil || v.Enabled {
				t.Fatal("definition", err)
			}
			preview := perform(t, s, request("POST", "/api/check", spec, testKey), 200)
			var check core.Inspection
			if err := json.Unmarshal([]byte(preview), &check); err != nil {
				t.Fatal(err)
			}
			switch file {
			case "feed", "json-list":
				if !v.Action.IsInbox() || v.Action.Processor.Type != file || v.Action.Output.Baseline != (file == "json-list") {
					t.Fatal("invalid inbox example")
				}
			case "release-event":
				if v.Trigger.Event != "releases.new" || v.Action.Event == nil {
					t.Fatal("unmatched event")
				}
			case "archive":
				if v.Action.Destination() != "archive" || v.Action.Auth != nil || v.Action.Output.Keep != 0 {
					t.Fatal("unexpected archive settings")
				}
			case "bitwarden-go-backup":
				a := check.Action.Auth
				if a == nil || a.SecretRef != "{{secret.BW_BACKUP}}" || check.Action.Request.URL != "https://vault.example.invalid/api/backup" || check.Action.Output.Keep != 0 || check.Action.Destination() != "archive" || len(check.Keys) != 1 || len(check.Warnings) == 0 || strings.Contains(preview, "MASKED_") {
					t.Fatal("unsafe backup example", preview)
				}
			case "split-download":
				r := check.Action.Output
				if r == nil || r.Connections != 4 || r.ChunkMB != 4 || r.PartRetries != 2 || r.Resume || r.Replace {
					t.Fatal("unexpected transfer defaults", preview)
				}
			case "query-version":
				upstream = v
			case "download-version":
				downstream = v
				if r := check.Action.Request; r == nil || r.URL != "https://example.invalid/archive?version=preview-data" {
					t.Fatal("unexpected handoff", preview)
				}
			}
		})
	}
	if !upstream.Policy.OnlyOnChange || upstream.Policy.SuccessData != "json" || upstream.Policy.JSONPointer != "/data/version" || downstream.Trigger.Type != "event" || upstream.Policy.SuccessEvent != downstream.Trigger.Event || downstream.Trigger.Event == "" {
		t.Fatal("version examples do not match")
	}
	if state := s.engine.Snapshot(); len(state.Tasks) != 0 || len(state.Runs) != 0 || len(state.Secrets) != 0 {
		t.Fatal("preview must not modify state")
	}
}

func TestSubscriptionAPIs(t *testing.T) {
	s := server(t)
	call := func(m, path, body string, code int) string {
		t.Helper()
		return perform(t, s, request(m, "/api/"+path, body, testKey), code)
	}
	perform(t, s, request("GET", "/api/inbox", "", ""), 401)
	perform(t, s, request("POST", "/api/preview-items", "{}", ""), 401)
	source := "<feed>" + strings.Repeat("<entry><title>duplicate</title><link href='javascript:alert(1)'/></entry>", 2) + "</feed>"
	body := `{"source":"` + source + `","processor":{"type":"feed"},"output":{"type":"inbox"}}`
	out := call("POST", "preview-items", body, 200)
	if !strings.Contains(out, `"duplicates":1`) || strings.Contains(out, "javascript:") || strings.Contains(out, `"key"`) {
		t.Fatal(out)
	}
	call("POST", "preview-items", strings.Replace(body, "<feed>", "<!DOCTYPE feed><feed>", 1), 400)
	call("POST", "preview-items", `{"source":"[]","processor":{"type":"json-list","title":"/name"},"output":{"type":"inbox"}}`, 200)
	call("GET", "inbox?page=0", "", 400)
	call("GET", "inbox?unread=x", "", 400)
	call("POST", "inbox/read", `{"ids":["test"]}`, 400)
	call("POST", "inbox/read", `{"ids":["test"],"read":true}`, 404)
	call("DELETE", "inbox", `{"ids":[]}`, 400)
	call("DELETE", "inbox", `{"ids":["test"]}`, 404)
	status := call("GET", "inbox?unread=true&page=1", "", 200)
	if !strings.Contains(status, `"items":[]`) || !strings.Contains(status, `"total":0`) {
		t.Fatal(status)
	}
	spec := `{"name":"news","action":{"type":"http","request":{"url":"https://example.invalid/feed"},"processor":{"type":"feed"},"output":{"type":"inbox"}}}`
	var task plan.Task
	if err := json.Unmarshal([]byte(call("POST", "tasks", spec, 201)), &task); err != nil {
		t.Fatal(err)
	}
	def := call("GET", "tasks/"+task.ID+"/export", "", 200)
	if !strings.Contains(def, "autotask/v2") || !strings.Contains(def, `"type":"http"`) || strings.Contains(def, `"type":"subscription"`) {
		t.Fatal(def)
	}
	call("POST", "definition", def, 200)
	for _, old := range []string{`{"type":"backup","backup":{"server":"https://example.invalid","secretRef":"{{secret.BW}}","keep":2}}`, `{"type":"download","request":{"url":"https://example.invalid/file","saveAs":"example.bin"}}`} {
		def := `{"format":"autotask/v1","task":{"name":"old","action":` + old + `}}`
		got := call("POST", "definition", def, 200)
		if !strings.Contains(got, `"type":"http"`) || !strings.Contains(got, `"output"`) {
			t.Fatal(got)
		}
	}
}
