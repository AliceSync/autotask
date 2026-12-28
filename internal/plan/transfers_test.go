package plan

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTransferValidation(t *testing.T) {
	normal := Spec{Name: "asset", Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/item"}, Output: &Output{Type: "file", SaveAs: "file.bin", Connections: 3, PartRetries: 2}}}
	normal.Defaults()
	if normal.Validate() != nil || normal.Action.Output.ChunkMB != 4 {
		t.Fatal("normal split")
	}
	for _, change := range []func(*Transfer){
		func(r *Transfer) { r.Resume = true },
		func(r *Transfer) { r.Method = "POST" },
		func(r *Transfer) { r.Body = "post data" },
		func(r *Transfer) { r.Connections = 17 },
		func(r *Transfer) { r.Connections = 1 },
		func(r *Transfer) { r.ChunkMB = 129 },
		func(r *Transfer) { r.PartRetries = -1 },
		func(r *Transfer) { r.PartRetries = 6 },
		func(r *Transfer) { r.Headers = []Header{{Name: "Range", Value: "bytes=1-10"}} },
		func(r *Transfer) { r.Headers = []Header{{Name: "If-Range", Value: "version"}} },
		func(r *Transfer) { r.Headers = []Header{{Name: "Accept-Encoding", Value: "gzip"}} },
	} {
		s := normal.Clone()
		v := Transfer{Request: *s.Action.Request, Output: *s.Action.Output}
		change(&v)
		s.Action.Request = &v.Request
		s.Action.Output = &v.Output
		if s.Validate() == nil {
			t.Fatal("accepted unsafe ranges", s.Action.Request)
		}
	}
	normal.Action.Output.Type = "response"
	normal.Action.Output.SaveAs = ""
	normal.Action.Output.MaxMB = 0
	if normal.Validate() == nil {
		t.Fatal("allowed split option on HTTP")
	}
}

func TestBackupValidationAndNoExportedKey(t *testing.T) {
	var s Spec
	if err := json.Unmarshal([]byte(`{"name":"test","action":{"type":"backup","backup":{"server":"https://example.invalid/base/","secretRef":"{{secret.DEMO}}"}}}`), &s); err != nil {
		t.Fatal(err)
	}
	s.Defaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.Action.Type != "http" || s.Action.Output.Type != "archive" || s.Action.Output.MaxMB != 128 || s.Action.Request.URL != "https://example.invalid/base/api/backup" || strings.Join(s.SecretNames(), ",") != "DEMO" {
		t.Fatal("backup defaults")
	}
	if s.Ready(Capabilities{}, func(string) bool { return false }) == nil {
		t.Fatal("missing key not rejected")
	}
	a, err := s.Render(Variables{Time: time.Now(), TaskID: "task", RunID: "run", Secrets: func(key string) (string, bool) { return "unpublished-test", key == "DEMO" }})
	if err != nil || a.Auth.Value != "unpublished-test" || s.Action.Auth.Value != "" {
		t.Fatal("bad rendering")
	}
	if b, err := json.Marshal(a); err != nil || strings.Contains(string(b), "unpublished-test") {
		t.Fatal("leaked key")
	}
	for _, bad := range []string{"http://example.invalid", "https://host/api/backup", "https://user:password@host/", "https://host?x=1", "https://{{bad}}.invalid", "https://host/%2e%2e", "https://host/#frag", "https://host/../x", "https://host/foo\\bar", "https://host/abc?", "https://host/api/time"} {
		spec := s.Clone()
		spec.Action.Request.URL = bad + "/api/backup"
		if spec.Validate() == nil {
			t.Fatal(bad)
		}
	}
	for _, change := range []func(*Spec){
		func(v *Spec) { v.Action.Auth.SecretRef = "literal" },
		func(v *Spec) { v.Action.Auth.SecretRef = "Bearer {{secret.TEST}}" },
		func(v *Spec) { v.Action.Output.Keep = 1 },
		func(v *Spec) { v.Action.Output.MaxMB = 5000 },
		func(v *Spec) { v.Trigger = Trigger{Type: "interval", Every: 5} },
		func(v *Spec) { v.Action.Event = &Event{Name: "bad"} },
	} {
		x := s.Clone()
		change(&x)
		if x.Validate() == nil {
			t.Fatal("invalid backup accepted")
		}
	}
}
func TestEventMappingValidation(t *testing.T) {
	s := Spec{Name: "map", Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/api"}},
		Policy: Policy{SuccessEvent: "version.seen", SuccessData: "json", JSONPointer: "/data/items/0/code"}}
	s.Defaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "relative", "/invalid~2", "/auth/token", "/field/password", strings.Repeat("/t", 35)} {
		x := s.Clone()
		x.Policy.JSONPointer = bad
		if x.Validate() == nil {
			t.Fatal(bad)
		}
	}
	x := s.Clone()
	x.Action.Request.Headers = []Header{{Name: "Authorization", Value: "Bearer {{secret.K}}"}}
	if x.Validate() == nil {
		t.Fatal("enabled field extraction on protected request")
	}
	for _, field := range []string{"file", "sha256", "invalid"} {
		x = s.Clone()
		x.Policy.SuccessData = field
		x.Policy.JSONPointer = ""
		if x.Validate() == nil {
			t.Error("unsupported handoff", field)
		}
	}
	s.Policy.SuccessEvent = ""
	if s.Validate() == nil {
		t.Fatal("missing event name")
	}
}

func TestComparePolicy(t *testing.T) {
	for _, tc := range []struct {
		kind, mode string
		valid      bool
	}{
		{"http", "", false}, {"http", "run_id", false}, {"http", "json", true}, {"http", "http_status", true},
		{"download", "http_status", true}, {"download", "file", false}, {"download", "sha256", true},
		{"backup", "sha256", false}, {"script", "run_id", false},
	} {
		s := Spec{Action: Action{Type: tc.kind}, Policy: Policy{SuccessEvent: "version.ready", SuccessData: tc.mode, OnlyOnChange: true}}
		if tc.mode == "json" {
			s.Policy.JSONPointer = "/value"
		}
		if tc.kind == "download" || tc.kind == "backup" {
			s.Action.Type = "http"
			s.Action.Output = &Output{Type: "file"}
			if tc.kind == "backup" {
				s.Action.Auth = &Auth{Type: "bitwarden-go"}
			}
		}
		if err := s.checkHandoff(); (err == nil) != tc.valid {
			t.Errorf("%v %v", tc, err)
		}
	}
}
