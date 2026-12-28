package plan

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDeliveryRules(t *testing.T) {
	v := &Notify{Mode: "custom", On: []string{"items", "failure", "cancelled"}, Channels: []string{"phone", "build"}, Title: "{{task}}", Message: "{{run_id}} {{bytes}} {{added}} {{status}}"}
	if v.Validate(true) != nil || v.Validate(false) != nil {
		t.Fatal("valid rule rejected")
	}
	if v.Match("success", 0) || !v.Match("success", 1) || !v.Match("timeout", 0) || !v.Match("failed", 0) || !v.Match("cancelled", 0) || v.Match("interrupted", 2) {
		t.Fatal("delivery rule mismatch")
	}
	title, body := v.Render(map[string]string{"task": "{{run_id}}", "run_id": "ID", "bytes": "128", "added": "5", "status": "ok"})
	if title != "{{run_id}}" || body != "ID 128 5 ok" {
		t.Fatal(title, body)
	}
	u := v.Clone()
	u.On[0] = "success"
	u.Channels[0] = "changed"
	if !u.Match("success", 0) || v.On[0] != "items" || v.Channels[0] == "changed" {
		t.Fatal("unexpected sharing")
	}
	if (&Notify{Mode: "inherit"}).Validate(true) == nil || (&Notify{Mode: "inherit"}).Validate(false) != nil || (&Notify{Mode: "off"}).Validate(true) != nil {
		t.Fatal("inherit scope")
	}
	for i, mut := range []func(*Notify){
		func(n *Notify) { n.Mode = "inherit" }, func(n *Notify) { n.Mode = "off" }, func(n *Notify) { n.Mode = "other" },
		func(n *Notify) { n.Title = "a\r\nb" }, func(n *Notify) { n.Title = "{{secret.KEY}}" }, func(n *Notify) { n.Message = "{{body}}" },
		func(n *Notify) { n.Message = "{{status}}}}" }, func(n *Notify) { n.Message = strings.Repeat("x", 2049) },
		func(n *Notify) { n.On = []string{"failed"} }, func(n *Notify) { n.On = []string{"success", "success"} }, func(n *Notify) { n.On = nil },
		func(n *Notify) { n.Channels = nil }, func(n *Notify) { n.Channels = []string{"../x"} }, func(n *Notify) { n.Channels = []string{"x", "x"} },
	} {
		n := v.Clone()
		mut(n)
		if n.Validate(false) == nil {
			t.Fatalf("bad rule %d", i)
		}
	}
}

func TestDeliveryChannelReferences(t *testing.T) {
	base := Channel{ID: "test_mobile", Name: "phone", Type: "ntfy", URL: "https://push.invalid/sub", TopicRef: "{{secret.TOPIC}}", SecretRef: "{{secret.TOKEN}}"}
	keys := map[string]string{"TOPIC": "private-topic", "TOKEN": "private-test-token", "URL": "https://events.invalid/test?key=private-value", "PROXY": "me:private-test"}
	get := func(k string) (string, bool) { v, ok := keys[k]; return v, ok }
	global := Network{Proxy: Proxy{Mode: "custom", URL: "socks5://proxy.invalid:1080", SecretRef: "{{secret.PROXY}}"}, DNS: Resolver{Mode: "system"}}
	task := Network{Proxy: Proxy{Mode: "direct"}, DNS: Resolver{Mode: "doh", URL: "https://resolver.invalid/dns-query"}}
	for _, p := range []struct{ kind, endpoint string }{
		{"ntfy", "https://push.invalid/sub/"}, {"bark", "https://push.invalid/sub/push"}, {"gotify", "https://push.invalid/sub/message"}, {"webhook", keys["URL"]},
	} {
		c := base
		c.Type = p.kind
		if p.kind != "ntfy" {
			c.TopicRef = ""
		}
		if p.kind == "webhook" {
			c.URL = ""
			c.URLRef = "{{secret.URL}}"
			c.Header = "X-Service"
		}
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		bound, err := c.Bind(global, &task, get)
		if err != nil || bound.Network != task || bound.Endpoint != p.endpoint || bound.Credential != keys["TOKEN"] {
			t.Fatal(p.kind, err)
		}
		if p.kind == "ntfy" && (bound.TopicValue != keys["TOPIC"] || !bound.Uses("TOPIC")) {
			t.Fatal("topic")
		}
		c.Network.Proxy.Mode = "global"
		bound, err = c.Bind(global, &task, get)
		if err != nil || bound.Network.DNS != task.DNS || bound.Network.Proxy.Credential != keys["PROXY"] || !bound.Uses("PROXY") || !bound.Uses("TOKEN") {
			t.Fatal("network", err)
		}
		raw, err := json.Marshal(bound)
		if err != nil || strings.Contains(string(raw), "private-") {
			t.Fatal("secret projection")
		}
		if _, err = c.Bind(global, &task, func(string) (string, bool) { return "", false }); err == nil {
			t.Fatal("missing reference")
		}
	}
	for i, mut := range []func(*Channel){
		func(c *Channel) { c.ID = "id!" }, func(c *Channel) { c.Name = "\n" }, func(c *Channel) { c.Type = "other" }, func(c *Channel) { c.SecretRef = "test" },
		func(c *Channel) { c.URL = "http://push.invalid" }, func(c *Channel) { c.URL += "?token=x" }, func(c *Channel) { c.URLRef = authRef },
		func(c *Channel) { c.Topic = "public" }, func(c *Channel) { c.TopicRef = "" }, func(c *Channel) { c.Priority = 6 }, func(c *Channel) { c.Group = "other" },
		func(c *Channel) { c.Type = "bark"; c.TopicRef = ""; c.SecretRef = "" }, func(c *Channel) { c.Type = "gotify"; c.TopicRef = ""; c.Priority = 11 },
		func(c *Channel) { c.Type = "webhook"; c.TopicRef = ""; c.Header = "Host" },
		func(c *Channel) { c.Type = "webhook"; c.TopicRef = ""; c.Header = "X-Sender"; c.SecretRef = "" },
		func(c *Channel) { c.Network.Proxy.Mode = "bad" },
	} {
		c := base
		mut(&c)
		if c.Validate() == nil {
			t.Errorf("bad channel %d", i)
		}
	}
	for _, bad := range []string{"http://plain.invalid", "https://name:pass@host.invalid", "{{bad}}", ""} {
		c := Channel{ID: "hook", Type: "webhook", Name: "test", URLRef: "{{secret.URL}}"}
		if _, err := c.Bind(Network{}, nil, func(string) (string, bool) { return bad, true }); err == nil {
			t.Error("bad private URL")
		}
	}
}

func TestWebhookPayload(t *testing.T) {
	c := Channel{ID: "hook", Name: "Hook", Type: "webhook", URL: "https://notify.example.invalid/submit", Payload: `{"type":"text","detail":[{{json:title}},{{json:message}},{{json:task_id}},{{json:run_id}},{{json:status}},{{json:content}}]}`}
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	v := map[string]string{"title": "A\"},\"admin\":true,\n", "message": "{{json:title}}", "task_id": "a", "run_id": "b", "status": "failed", "content": "A\\B"}
	raw, err := c.WebhookPayload(v)
	var result struct{ Detail []string }
	if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Detail) != 6 {
		t.Fatal(err, string(raw))
	}
	for i, k := range []string{"title", "message", "task_id", "run_id", "status", "content"} {
		if result.Detail[i] != v[k] {
			t.Fatalf("%s changed", k)
		}
	}
	v["message"] = strings.Repeat("x", 65536)
	if _, err = c.WebhookPayload(v); err == nil {
		t.Error("oversize")
	}
	for _, invalid := range []string{
		`{"key":"static"}`, `{"key":{{json:secret}}}`, `{"key":"{{json:title}}"}`, `{"key":{{json:title}},"key":false}`,
		`{ {{json:title}} : {{json:content}} }`, `[{{json:message}}]`, `{"key":{{json:message}}}{}`,
		`{"x":[` + strings.Repeat("{{json:status}},", 16) + `{{json:status}}]}`,
		`{"x":{{json:status}}}` + strings.Repeat(" ", 8192),
	} {
		c.Payload = invalid
		if c.Validate() == nil {
			t.Errorf("accepted %.64s", invalid)
		}
	}
	c.Type = "ntfy"
	c.Topic = "topic"
	c.Payload = `{"text":{{json:content}}}`
	if c.Validate() == nil {
		t.Error("ntfy custom payload")
	}
}

func FuzzWebhookValues(f *testing.F) {
	for _, s := range []string{"hello", "new\nline", "{{json:message}}", "通知 🐦", "\"},\"extra\":1,\"x\":\""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, message string) {
		if len(message) > 4096 || !utf8.ValidString(message) {
			return
		}
		c := Channel{Payload: `{"text":{{json:message}},"key":[{{json:message}}]}`}
		data, err := c.WebhookPayload(map[string]string{"message": message})
		var got map[string]any
		if err != nil || json.Unmarshal(data, &got) != nil || len(got) != 2 || got["text"] != message {
			t.Fatal("message changed JSON structure", err)
		}
		list, ok := got["key"].([]any)
		if !ok || len(list) != 1 || list[0] != message {
			t.Fatal("repeated placeholder")
		}
	})
}
