package plan

import (
	"strings"
	"testing"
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

func TestArchiveOptions(t *testing.T) {
	s := signingSpec()
	s.Action.Output = &Output{Type: "archive", Connections: 3, SaveAs: "snapshot.dat", MediaType: "application/octet-stream", MinBytes: 20, RangePolicy: "range"}
	s.Defaults()
	if err := s.Validate(); err != nil || s.Action.Output.MaxMB != 128 {
		t.Fatal(err)
	}
	for _, f := range []func(*Output){
		func(o *Output) { o.MediaType = "invalid" }, func(o *Output) { o.MinBytes = -1 }, func(o *Output) { o.MinBytes = 1 << 31 }, func(o *Output) { o.RangePolicy = "invalid" }, func(o *Output) { o.SaveAs = "receipt.json" }, func(o *Output) { o.SaveAs = "SHA256SUMS.txt" }, func(o *Output) { o.SaveAs = "../file" }, func(o *Output) { o.Replace = true },
	} {
		bad := s.Clone()
		f(bad.Action.Output)
		if bad.Validate() == nil {
			t.Fatal(bad.Action.Output)
		}
	}
	s.Action.Output.SaveAs = "{{name}}"
	s.Params = map[string]string{"name": "receipt.json"}
	if s.Validate() == nil {
		t.Fatal("reserved manifest")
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
		{"archive", "sha256", true}, {"script", "run_id", false},
	} {
		s := Spec{Action: Action{Type: tc.kind}, Policy: Policy{SuccessEvent: "version.ready", SuccessData: tc.mode, OnlyOnChange: true}}
		if tc.mode == "json" {
			s.Policy.JSONPointer = "/value"
		}
		if tc.kind == "download" || tc.kind == "archive" {
			s.Action.Type = "http"
			s.Action.Output = &Output{Type: "file"}
			if tc.kind == "archive" {
				s.Action.Output.Type = "archive"
			}
		}
		if err := s.checkHandoff(); (err == nil) != tc.valid {
			t.Errorf("%v %v", tc, err)
		}
	}
}
