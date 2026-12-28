package run

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"autotask/internal/plan"
)

func TestPushProtocols(t *testing.T) {
	const fixture = "private-synthetic"
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload map[string]any
		if json.NewDecoder(r.Body).Decode(&payload) != nil || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Cookie") != "" || payload["title"] != "Title" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("wire request")
		}
		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/ntfy/":
			if auth != "Bearer "+fixture || payload["topic"] != "topic-from-vault" || payload["message"] != "First\nSecond" || payload["priority"] != float64(4) {
				t.Error("ntfy")
			}
		case "/push":
			if auth != "" || payload["device_key"] != fixture || payload["group"] != "jobs" || payload["body"] != "First\nSecond" {
				t.Error("bark")
			}
			io.WriteString(w, `{"code":200,"message":"ok"}`)
		case "/proxy/message":
			if auth != "" || r.Header.Get("X-Gotify-Key") != fixture || payload["message"] != "First\nSecond" || payload["priority"] != float64(7) {
				t.Error("gotify")
			}
		case "/web":
			if r.Header.Get("X-Test-Key") != fixture || r.URL.Query().Get("access") != fixture || payload["task_id"] != "task" || payload["run_id"] != "run" || payload["status"] != "success" {
				t.Error("webhook")
			}
		case "/custom":
			nested, _ := payload["nested"].(map[string]any)
			if auth != "Bearer "+fixture || nested["text"] != "Title\nFirst\nSecond" || payload["result"] != "success" || len(payload) != 3 {
				t.Error("custom webhook")
			}
		case "/dup/push":
			io.WriteString(w, `{"code":401,"code":200}`)
		case "/error":
			w.WriteHeader(500)
			io.WriteString(w, fixture)
		case "/redirect":
			http.Redirect(w, r, "/secret", 302)
		case "/fail/push":
			io.WriteString(w, `{"code":401,"message":"private-synthetic"}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	runner, _ := testArchive(t, server)
	ch := []plan.Channel{
		{Type: "ntfy", URL: server.URL + "/ntfy/", TopicRef: "{{secret.TOPIC}}", Priority: 4},
		{Type: "bark", URL: server.URL + "/push", Group: "jobs"},
		{Type: "gotify", URL: server.URL + "/proxy", Priority: 7},
		{Type: "webhook", URLRef: "{{secret.URL}}", Header: "X-Test-Key"},
		{Type: "webhook", URL: server.URL + "/custom", Payload: `{"title":{{json:title}},"nested":{"text":{{json:content}}},"result":{{json:status}}}`},
		{Type: "bark", URL: server.URL + "/dup"},
		{Type: "webhook", URL: server.URL + "/error"},
		{Type: "webhook", URL: server.URL + "/redirect"},
		{Type: "bark", URL: server.URL + "/fail"},
	}
	for i, c := range ch {
		c.Name, c.ID, c.SecretRef = "test", "id", "{{secret.KEY}}"
		bound, e := c.Bind(plan.Network{}, nil, func(k string) (string, bool) {
			switch k {
			case "TOPIC":
				return "topic-from-vault", true
			case "URL":
				return server.URL + "/web?access=" + fixture, true
			}
			return fixture, k == "KEY"
		})
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := json.Marshal(bound)
		if strings.Contains(string(raw), fixture) || strings.Contains(string(raw), "topic-from-vault") {
			t.Fatal("wire settings leaked")
		}
		_, err := runner.Push(context.Background(), bound, Notification{Title: "Title", Message: "First\nSecond", Status: "success", TaskID: "task", RunID: "run"})
		if (err == nil) != (i < 5) || err != nil && strings.Contains(err.Error(), fixture) {
			t.Fatal(i, err)
		}
	}
	if calls.Load() != int32(len(ch)) {
		t.Fatal("duplicate delivery")
	}
}
