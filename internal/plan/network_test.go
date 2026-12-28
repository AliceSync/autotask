package plan

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWireMigration(t *testing.T) {
	for _, v := range []struct{ raw, output string }{
		{`{"type":"download","request":{"url":"https://example.invalid/p","saveAs":"{{date}}.bin","connections":4,"partRetries":3,"maxMB":166,"replace":true}}`, "file"},
		{`{"type":"backup","backup":{"server":"https://example.invalid/vault/","secretRef":"{{secret.API}}","keep":7}}`, "archive"},
		{`{"type":"http","request":{"url":"https://example.invalid/p"}}`, "response"},
	} {
		s := Spec{Name: "test"}
		if err := json.Unmarshal([]byte(v.raw), &s.Action); err != nil {
			t.Fatal(err)
		}
		s.Defaults()
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		if s.Action.Destination() != v.output || s.Action.Type != "http" {
			t.Fatal("old type escaped")
		}
		data, err := json.Marshal(s.Action)
		if err != nil || strings.Contains(string(data), `"type":"backup"`) || strings.Contains(string(data), `"type":"download"`) {
			t.Fatal(string(data))
		}
		var next Action
		if err = json.Unmarshal(data, &next); err != nil {
			t.Fatal(err)
		}
		if v.output == "file" && (next.Output.MaxMB != 166 || !next.Output.Replace || next.Output.Connections != 4 || next.Output.PartRetries != 3) {
			t.Fatal("lost file options")
		}
		if v.output == "archive" && (!next.Signed() || next.Output.Keep != 7 || next.Request.URL != "https://example.invalid/vault/api/backup") {
			t.Fatal("wrong signature adapter")
		}
	}
	for _, bad := range []string{`{"type":"backup","backup":{"server":"https://example.invalid","signingKey":"oops"}}`, `{"type":"download","request":{"url":"http://example.invalid","bad":"oops"}}`, `{"type":"http","request":{"url":"https://x"},"auth":{"type":"bearer","value":"raw"}}`, `{"type":"download","output":{"type":"file"}}`} {
		var a Action
		if json.Unmarshal([]byte(bad), &a) == nil {
			t.Error(bad)
		}
	}
}

func TestNetworkComposition(t *testing.T) {
	p := Spec{Name: "订阅", Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/feed"}, Auth: &Auth{Type: "header", Header: "X-Key", SecretRef: "{{secret.TEST}}"}, Processor: &Processor{Type: "feed"}, Output: &Output{Type: "inbox"}}, Policy: Policy{SuccessData: "count", SuccessEvent: "items.new"}}
	p.Defaults()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	v, err := p.Render(Variables{Time: time.Now(), Secrets: func(string) (string, bool) { return "not-exportable", true }})
	data, _ := json.Marshal(v)
	if err != nil || strings.Contains(string(data), "not-exportable") || p.Action.Auth.Value != "" || v.Auth.Value == "" {
		t.Fatal("secret projection")
	}
	for _, bad := range []func(*Spec){
		func(s *Spec) { s.Action.Request.Method = "POST" },
		func(s *Spec) { s.Action.Request.Headers = []Header{{Name: "If-None-Match", Value: "test"}} },
		func(s *Spec) { s.Action.Request.Headers = []Header{{Name: "x-key", Value: "test"}} },
		func(s *Spec) { s.Action.Auth.Header = "Range" },
		func(s *Spec) { s.Action.Auth.SecretRef = "literal" },
		func(s *Spec) { s.Action.Request.URL = "http://example.invalid/" },
		func(s *Spec) { s.Action.Output.Keep = 2 },
		func(s *Spec) { s.Action.Output.FirstLimit = 201 },
		func(s *Spec) { s.Action.Output.Type = "response" },
		func(s *Spec) { s.Action.Processor.Type = "json-list" },
		func(s *Spec) { s.Action.Processor = &Processor{Type: "json-list", Title: "/token"} },
		func(s *Spec) { s.Action.Processor = &Processor{Type: "json-list", Title: "/name", Items: "bad"} },
		func(s *Spec) { s.Action.Processor = nil },
		func(s *Spec) { s.Action.Output = nil },
		func(s *Spec) { s.Policy.SuccessData = "items" },
		func(s *Spec) { s.Policy.OnlyOnChange = true },
	} {
		s := p.Clone()
		bad(&s)
		if s.Validate() == nil {
			t.Errorf("unexpected success %+v", s)
		}
	}
}

func TestStableNetworkDefaults(t *testing.T) {
	for _, expr := range []string{"", "200-299", "200"} {
		s := Spec{Name: "feed", Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/", Expect: expr}, Processor: &Processor{Type: "feed"}, Output: &Output{Type: "inbox"}}}
		s.Defaults()
		if s.Action.Request.Expect != "200" || s.Action.Output.FirstLimit != 20 {
			t.Fatal(s)
		}
	}
	s := Spec{Name: "archive", Params: map[string]string{"topic": "daily"}, Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/", Headers: []Header{{Name: "Authorization", Value: "Bearer {{secret.ACCESS}}"}}, Body: "{{topic}}", Method: "POST"}, Output: &Output{Type: "archive"}}}
	s.Defaults()
	scope := func(s Spec, k string, override map[string]string) string {
		v, err := s.Render(Variables{Time: time.Now(), Secrets: func(_ string) (string, bool) { return k, true }, Overrides: override})
		if err != nil || len(v.Request.ArchiveScope) != 64 {
			t.Fatal(err)
		}
		return v.Request.ArchiveScope
	}
	base := scope(s, "a", nil)
	s.Name = "changed"
	s.Action.Output.Keep = 4
	if base != scope(s, "b", map[string]string{"topic": "daily"}) {
		t.Fatal("unstable scope or secret digest")
	}
	if base == scope(s, "b", map[string]string{"topic": "other"}) {
		t.Fatal("parameter not scoped")
	}
	s.Action.Request.Headers[0].Value = "Bearer {{secret.OTHER}}"
	if base == scope(s, "a", nil) {
		t.Fatal("changed header reference ignored")
	}
}
