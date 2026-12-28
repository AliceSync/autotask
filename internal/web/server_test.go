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
	e, err := core.Open(filepath.Join(t.TempDir(), "app"), core.Options{Limits: core.Limits{Workers: 2}})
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
	for _, path := range []string{"/", "/favicon.svg", "/app.js", "/dialogs.js", "/permissions.js", "/editor.js", "/ui.js", "/style.css", "/signing.js", "/subscriptions.js", "/signing-presets.js", "/credentials.js", "/templates.js", "/network.js", "/notifications.js", "/run.js"} {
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
	if json.Unmarshal([]byte(out), &view) != nil || view.Limits != v || view.Capabilities.Exec {
		t.Fatal("wrong limits")
	}
	perform(t, s, request("POST", "/api/runs/absent/verify", `{"file":"other"}`, testKey), 400)
	perform(t, s, request("POST", "/api/runs/absent/verify", `{}`, testKey), 404)
	perform(t, s, request("POST", "/api/runs/absent/verify", `{}`, ""), 401)
}

func TestTransferExamples(t *testing.T) {
	s := server(t)
	var upstream, downstream plan.Spec
	for _, file := range []string{"hmac-api", "hmac-clock", "hmac-webhook", "bitwarden-go-backup", "split-download", "query-version", "download-version", "archive", "feed", "json-list", "release-event"} {
		t.Run(file, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("..", "..", "examples", file+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var def struct {
				Format string    `json:"format"`
				Task   plan.Spec `json:"task"`
			}
			if err := json.Unmarshal(b, &def); err != nil || def.Task.Enabled || def.Format != "autotask/v3" || strings.Contains(string(b), `"type": "backup"`) || strings.Contains(string(b), `"type": "download"`) {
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
			case "hmac-api", "hmac-clock", "hmac-webhook":
				a := check.Action.Auth
				if a == nil || a.Type != "hmac" || a.Signing == nil || check.Action.Destination() != "response" || len(check.Keys) != 1 || strings.Contains(preview, "MASKED_") {
					t.Fatal("incorrect HMAC example", preview)
				}
				if file == "hmac-api" && *a.Signing != plan.SigningProfiles()["api"] {
					t.Fatal("API defaults drifted")
				}
				if file == "hmac-webhook" && *a.Signing != plan.SigningProfiles()["combined"] {
					t.Fatal("webhook defaults drifted")
				}
				if file == "hmac-clock" && (check.ClockURL != "https://example.invalid/date" || a.Signing.Algorithm != "sha512") {
					t.Fatal("clock preset drifted")
				}
				raw, _ := json.Marshal(a.Signing)
				perform(t, s, request("POST", "/api/preview-signing", string(raw), testKey), 200)
			case "bitwarden-go-backup":
				a := check.Action.Auth
				if a == nil || a.Type != "hmac" || check.Action.Output.MinBytes != 29 || check.ClockURL != "https://vault.example.invalid/api/time" || a.SecretRef != "{{secret.BW_BACKUP}}" || check.Action.Request.URL != "https://vault.example.invalid/api/backup" || check.Action.Output.Keep != 0 || check.Action.Destination() != "archive" || len(check.Keys) != 1 || len(check.Warnings) == 0 || strings.Contains(preview, "MASKED_") {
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
	if !strings.Contains(def, "autotask/v3") || !strings.Contains(def, `"type":"http"`) || strings.Contains(def, `"type":"subscription"`) {
		t.Fatal(def)
	}
	call("POST", "definition", def, 200)
	for _, old := range []string{"autotask/v1", "autotask/v2", "unknown"} {
		call("POST", "definition", strings.Replace(def, "autotask/v3", old, 1), 400)
	}
	call("POST", "definition", strings.Replace(def, `"url":`, `"URL":"https://elsewhere.invalid","url":`, 1), 400)
	call("POST", "definition", strings.Replace(def, "autotask/v3", "invalid", 1), 400)
}

func TestSigningAPI(t *testing.T) {
	s := server(t)
	const path = "/api/preview-signing"
	const fake = "local-synthetic-key-only"
	perform(t, s, request("PUT", "/api/secrets/NAME", `{"value":"`+fake+`"}`, testKey), 200)
	profiles := plan.SigningProfiles()
	for k, r := range profiles {
		raw, _ := json.Marshal(r)
		perform(t, s, request("POST", path, string(raw), ""), 401)
		resp := perform(t, s, request("POST", path, string(raw), testKey), 200)
		if !strings.Contains(resp, "autotask-demo-key") || strings.Contains(resp, fake) || strings.Contains(resp, "NAME") {
			t.Error("unsafe sample", k)
		}
		for _, extra := range []string{`"secretRef":"{{secret.NAME}}"`, `"key":"bad"`, `"url":"https://example.invalid"`, `"body":"test"`} {
			perform(t, s, request("POST", path, "{"+extra+","+string(raw[1:]), testKey), 400)
		}
	}
	rule := profiles["api"]
	rule.ClockPath, rule.ClockPointer, rule.ClockUnit = "time", "/timestamp", "s"
	example := plan.Spec{Name: "demo", Action: plan.Action{Type: "http", Request: &plan.Request{URL: "https://example.invalid/prefix/api/snapshot"}, Auth: &plan.Auth{Type: "hmac", Signing: &rule, SecretRef: "{{secret.NAME}}"}, Output: &plan.Output{Type: "archive", Connections: 3}}}
	data, _ := json.Marshal(example)
	task := perform(t, s, request("POST", "/api/tasks", string(data), testKey), 201)
	var record plan.Task
	if json.Unmarshal([]byte(task), &record) != nil || record.Enabled || record.Action.Output.Connections != 3 {
		t.Fatal("archive settings")
	}
	checked := perform(t, s, request("POST", "/api/check", string(data), testKey), 200)
	if !strings.Contains(checked, "https://example.invalid/prefix/api/time") || strings.Contains(checked, fake) {
		t.Fatal("preflight")
	}
	exported := perform(t, s, request("GET", "/api/tasks/"+record.ID+"/export", "", testKey), 200)
	if !strings.Contains(exported, `"type":"hmac"`) || strings.Contains(exported, fake) {
		t.Fatal("export")
	}
	if len(s.engine.Snapshot().Runs) != 0 {
		t.Fatal("preview started a job")
	}
}

func TestSettingsAndDeliveryAPI(t *testing.T) {
	s := server(t)
	const credential = "not-an-external-secret"
	call := func(method, path, body string, status int) string {
		t.Helper()
		raw := perform(t, s, request(method, "/api/"+path, body, testKey), status)
		if strings.Contains(raw, credential) {
			t.Fatal("request returned a credential", path)
		}
		return raw
	}
	for _, path := range []string{"/api/settings", "/api/notifications/test"} {
		method := "PUT"
		if strings.HasSuffix(path, "/test") {
			method = "POST"
		}
		perform(t, s, request(method, path, "{}", ""), 401)
		r := request(method, path, "{}", testKey)
		r.Header.Set("Origin", "https://foreign.invalid")
		perform(t, s, r, 403)
	}
	for _, body := range []string{`null`, `[]`, `{"revision":0,"revision":1}`, `{"network":{"proxy":{"mode":"direct","mode":"inherit"}}}`, `{"secret":"bad"}`, `{"network":{"proxy":{"mode":"custom","url":"http://p:q@proxy.invalid"}}}`, `{"notify":{"mode":"custom","channels":["missing"],"on":["failure"]}}`, `{"channels":[{"name":"web","id":"hook","type":"webhook","url":"https://example.invalid/hook?key=x"}]}`} {
		call("PUT", "settings", body, 400)
	}
	const ntfy = `{"id":"news","name":"News","type":"ntfy","url":"https://push.invalid/base","topicRef":"{{secret.TOPIC}}"}`
	const local = `{"id":"phone","name":"Local","type":"bark","url":"https://127.0.0.1/push","secretRef":"{{secret.DEVICE}}","network":{"proxy":{"mode":"global"},"dns":{"mode":"system"}}}`
	settings := `{"revision":0,"network":{"proxy":{"mode":"custom","url":"https://proxy.invalid","secretRef":"{{secret.PXY}}"},"dns":{"mode":"doh","url":"https://resolver.invalid/query"}},"channels":[` + ntfy + `,` + local + `],"notify":{"mode":"custom","channels":["news"],"on":["success"]}}`
	call("PUT", "settings", settings, 400)
	for k, v := range map[string]string{"PXY": "test:" + credential, "TOPIC": credential, "DEVICE": credential, "TOKEN": credential} {
		call("PUT", "secrets/"+k, `{"value":"`+v+`"}`, 200)
	}
	call("PUT", "settings", strings.Replace(settings, local, ntfy, 1), 400)
	if raw := call("PUT", "settings", settings, 200); !strings.Contains(raw, `"revision":1`) {
		t.Fatal(raw)
	}
	call("PUT", "settings", settings, 409)
	call("DELETE", "secrets/TOPIC", "", 400)
	const task = `{"name":"new job","action":{"type":"http","request":{"url":"https://service.invalid/report"},"auth":{"type":"oauth2","secretRef":"{{secret.TOKEN}}","placement":"query","parameter":"key","exchange":{"url":"https://accounts.invalid/token","grant":"client_credentials","clientId":"unit"}},"network":{"proxy":{"mode":"direct"}}},"notify":{"mode":"custom","on":["failure"],"channels":["news","phone"],"title":"{{status}}"}}`
	var v core.Inspection
	if err := json.Unmarshal([]byte(call("POST", "check", task, 200)), &v); err != nil || v.Route == nil || v.Route.Proxy.Mode != "direct" || v.Route.DNS.Mode != "doh" || len(v.Notifications) != 2 || v.Notifications[0].Network != *v.Route || v.Notifications[1].Network.Proxy.Mode != "custom" || v.Notifications[1].Network.DNS.Mode != "system" {
		t.Fatal(v, err)
	}
	if warnings := strings.Join(v.Warnings, " "); !strings.Contains(warnings, "渠道「Local」的目标地址") || !strings.Contains(warnings, "渠道「Local」的代理未指定") || strings.Count(warnings, "DoH 解析器未指定") != 1 {
		t.Fatal("route diagnostics", warnings)
	}
	var item plan.Task
	if err := json.Unmarshal([]byte(call("POST", "tasks", task, 201)), &item); err != nil || item.ID == "" {
		t.Fatal(err)
	}
	def := call("GET", "tasks/"+item.ID+"/export", "", 200)
	for _, element := range []string{"proxy.invalid", "resolver.invalid", "push.invalid", "{{secret.TOPIC}}", "{{secret.DEVICE}}", "{{secret.PXY}}"} {
		if strings.Contains(def, element) {
			t.Fatal("channel or global configuration escaped into export", element)
		}
	}
	if !strings.Contains(def, `"placement":"query"`) || !strings.Contains(def, `"channels":["news","phone"]`) {
		t.Fatal(def)
	}
	call("POST", "definition", def, 200)
	for _, old := range []string{"autotask/v1", "autotask/v2", "unknown"} {
		call("POST", "definition", strings.Replace(def, "autotask/v3", old, 1), 400)
	}
	call("POST", "definition", strings.Replace(def, `"url":`, `"URL":"https://elsewhere.invalid","url":`, 1), 400)
	call("POST", "definition", strings.Replace(def, `"mode":"direct"`, `"mode":"direct","mode":"custom"`, 1), 400)
	call("PUT", "settings", `{"revision":1}`, 400)
	call("POST", "notifications/test", `{"channel":`+local+`,"taskId":"absent"}`, 404)
	call("POST", "notifications/test", `{"channel":`+ntfy+`,"network":{"dns":{"mode":"bad"}}}`, 400)
	// An explicit loopback address is rejected before any dial. Even test
	// messages are subject to normal host restrictions.
	result := call("POST", "notifications/test", `{"channel":`+local+`,"taskId":"`+item.ID+`"}`, 200)
	if !strings.Contains(result, `"state":"failed"`) || !strings.Contains(result, "私网访问") {
		t.Fatal(result)
	}
	var state core.Snapshot
	if err := json.Unmarshal([]byte(call("GET", "state", "", 200)), &state); err != nil || state.Settings.Revision != 1 || len(state.Runs) != 0 || len(state.Tasks) != 1 || state.Tasks[0].Notify.Mode != "custom" || state.Tasks[0].Notify.Title != "" {
		t.Fatal("settings state")
	}
}

func TestPermissionsAPI(t *testing.T) {
	s := server(t)
	const path = "/api/permissions/exec"
	const body = `{"revision":0,"enabled":true}`
	perform(t, s, request("PUT", path, body, ""), 401)
	perform(t, s, request("PUT", path, body, "bad"), 401)
	cross := request("PUT", path, body, testKey)
	cross.Header.Set("Origin", "https://example.invalid")
	perform(t, s, cross, 403)
	for _, invalid := range []string{`{}`, `{"enabled":true}`, `{"revision":-1,"enabled":true}`, `{"revision":0}`, `{"revision":null,"enabled":false}`, `{"revision":0,"enabled":null}`, `{"revision":0,"enabled":"true"}`, `{"revision":0,"enabled":true,"enabled":false}`, `{"revision":0,"Enabled":true}`, `{"revision":0,"enabled":true,"private":true}`} {
		perform(t, s, request("PUT", path, invalid, testKey), 400)
	}
	perform(t, s, request("PUT", "/api/permissions/bad", body, testKey), 400)
	perform(t, s, request("PUT", "/api/settings", `{"network":{},"revision":0,"exec":true}`, testKey), 400)
	session := perform(t, s, request("POST", "/api/login", `{"token":"`+testKey+`"}`, ""), 200)
	var auth struct {
		Session string `json:"session"`
	}
	if json.Unmarshal([]byte(session), &auth) != nil || auth.Session == "" {
		t.Fatal("missing session")
	}
	var p core.Permissions
	before := perform(t, s, request("GET", "/api/state", "", auth.Session), 200)
	result := perform(t, s, request("PUT", path, body, auth.Session), 200)
	if json.Unmarshal([]byte(result), &p) != nil || !p.Exec || p.Private || p.Revision != 1 || !strings.Contains(result, `"utlsBuilt"`) {
		t.Fatal(result)
	}
	perform(t, s, request("PUT", path, body, auth.Session), 409)
	after := perform(t, s, request("GET", "/api/state", "", auth.Session), 200)
	if before == after || !strings.Contains(after, `"exec":true`) {
		t.Fatal(after)
	}
	perform(t, s, request("PUT", path, `{"revision":1,"enabled":false}`, auth.Session), 200)
	perform(t, s, request("POST", "/api/logout", "{}", auth.Session), 200)
	perform(t, s, request("PUT", path, `{"revision":2,"enabled":true}`, auth.Session), 401)
	if s.engine.Snapshot().Capabilities.Exec {
		t.Fatal("expired session granted execution")
	}
}

func TestReviewManualRun(t *testing.T) {
	s := server(t)
	call := func(method, path, body string, status int) string {
		t.Helper()
		return perform(t, s, request(method, "/api/"+path, body, testKey), status)
	}
	call("PUT", "secrets/KEY", `{"value":"temporary-local-only"}`, 200)
	httpSpec := `{"name":"Draft","params":{"city":"A","lines":"\nfirst\r\nsecond"},"trigger":{"type":"event","event":"tick"},"action":{"type":"http","request":{"url":"https://test.invalid/lookup?q={{url:city}}&id={{task_id}}","method":"POST","headers":[{"name":"X-Auth","value":"Bearer {{secret.KEY}}"}],"body":"{{lines}}|{{event}}|{{event_data}}|{{run_id}}"}}}`
	var task plan.Task
	if err := json.Unmarshal([]byte(call("POST", "tasks", httpSpec, 201)), &task); err != nil {
		t.Fatal(err)
	}
	base := "tasks/" + task.ID
	input := `{"revision":1,"params":{"city":"X Y&Z"}}`
	perform(t, s, request("POST", "/api/"+base+"/preview", input, ""), 401)
	body := call("POST", base+"/preview", input, 200)
	var checked core.Inspection
	if json.Unmarshal([]byte(body), &checked) != nil || checked.Review == "" || checked.Action.Request == nil || strings.Contains(body, "temporary-local-only") || len(checked.Dates) > 0 {
		t.Fatal("invalid review response")
	}
	r := checked.Action.Request
	if r.URL != "https://test.invalid/lookup?q=X+Y%26Z&id="+task.ID || checked.RunID == "" || r.Body != "\nfirst\r\nsecond|||"+checked.RunID || r.Headers[0].Value != "Bearer MASKED_KEY" {
		t.Fatal("manual preview did not use the correct values")
	}
	call("POST", base+"/preview", `{"revision":2}`, 409)
	call("POST", base+"/preview", `{"revision":1,"params":{"missing":"value"}}`, 400)
	call("POST", base+"/preview", `{"revision":1,"params":{"city":null}}`, 400)
	call("POST", "tasks/missing/preview", input, 404)
	var unchanged plan.Task
	if json.Unmarshal([]byte(call("GET", base, "", 200)), &unchanged) != nil || unchanged.Params["city"] != "A" || len(s.engine.Snapshot().Runs) != 0 {
		t.Fatal("preview had side effects")
	}

	if err := json.Unmarshal([]byte(call("POST", "tasks", `{"name":"local event","params":{"a":"zero","b":"default"},"action":{"type":"event","event":{"name":"local","data":"{{a}} {{b}}"}}}`, 201)), &task); err != nil {
		t.Fatal(err)
	}
	base = "tasks/" + task.ID
	preview := func() string {
		t.Helper()
		var d core.Inspection
		if json.Unmarshal([]byte(call("POST", base+"/preview", `{"revision":1,"params":{"a":"line1\nline2","b":"new"}}`, 200)), &d) != nil || d.Review == "" || d.Action.Event.Data != "line1\nline2 new" {
			t.Fatal("bad event preview")
		}
		return d.Review
	}
	submit := func(review string, status int) {
		t.Helper()
		call("POST", base+"/run", `{"revision":1,"params":{"b":"new","a":"line1\nline2"},"review":"`+review+`"}`, status)
	}
	tag := preview()
	call("POST", base+"/run", `{"revision":1,"review":null}`, 400)
	call("POST", base+"/run", `{"revision":1,"review":""}`, 409)
	call("POST", base+"/run", `{"revision":1,"params":{"b":"different"},"review":"`+tag+`"}`, 409)
	call("PUT", "secrets/KEY", `{"value":"changed"}`, 200)
	submit(tag, 409)
	tag = preview()
	call("PUT", "settings", `{"revision":0,"network":{"proxy":{"mode":"direct"}}}`, 200)
	submit(tag, 409)
	tag = preview()
	call("PUT", "permissions/exec", `{"revision":0,"enabled":false}`, 200)
	submit(tag, 409)
	tag = preview()
	call("PUT", "limits", `{"revision":0,"workers":1,"downloads":1,"connections":2}`, 200)
	submit(tag, 409)
	if len(s.engine.Snapshot().Runs) != 0 {
		t.Fatal("stale review created a run")
	}
	tag = preview()
	listener := `{"name":"receiver","enabled":true,"trigger":{"type":"event","event":"local"},"action":{"type":"event","event":{"name":"end"}}}`
	var target plan.Task
	if err := json.Unmarshal([]byte(call("POST", "tasks", listener, 201)), &target); err != nil {
		t.Fatal(err)
	}
	submit(tag, 409)
	var related core.Inspection
	if json.Unmarshal([]byte(call("POST", base+"/preview", `{"revision":1}`, 200)), &related) != nil || len(related.Subscribers) != 1 ||
		related.Subscribers[0].TaskID != target.ID || related.Subscribers[0].Event != "local" || related.Subscribers[0].Name != "receiver" {
		t.Fatal("missing enabled subscriber")
	}
	tag = preview()
	if _, err := s.engine.Toggle(target.ID, target.Revision, false); err != nil {
		t.Fatal(err)
	}
	submit(tag, 409)
	// Unrelated edits and disabled listeners are not dispatched.
	tag = preview()
	call("POST", "tasks", strings.Replace(listener, `"event":"local"`, `"event":"unrelated"`, 1), 201)
	submit(tag, 202)
	submit(tag, 202)
	if len(s.engine.Snapshot().Runs) != 1 {
		t.Fatal("reviewed run was not admitted once")
	}
}
