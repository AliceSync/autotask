package plan

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func signingSpec() Spec {
	rule := SigningProfiles()["api"]
	s := Spec{Name: "signed test", Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/service/{{path:file}}?q={{url:file}}"},
		Auth: &Auth{Type: "hmac", Signing: &rule, SecretRef: "{{secret.AUTH}}"}}, Params: map[string]string{"file": "a/b"}}
	s.Defaults()
	return s
}

func TestSigningRules(t *testing.T) {
	for k, v := range SigningProfiles() {
		if _, err := v.Compile(); err != nil {
			t.Fatal(k, err)
		}
	}
	s := signingSpec()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(s.SecretNames()) != 1 || s.SecretNames()[0] != "AUTH" {
		t.Fatal("unexpected secret references")
	}
	a, err := s.Render(Variables{Secrets: func(string) (string, bool) { return "synthetic-demo-value", true }})
	if err != nil || a.Request.URL != "https://example.invalid/service/a%2Fb?q=a%2Fb" {
		t.Fatal(err)
	}
	b, _ := json.Marshal(a)
	if strings.Contains(string(b), "synthetic-demo-value") || a.Auth.Value == "" {
		t.Fatal("credential exposed")
	}
	a.Auth.Signing.Encoding = "invalid"
	if s.Action.Auth.Signing.Encoding != "hex" {
		t.Fatal("rendered rule is shared")
	}
	for i, mutate := range []func(*Signing){
		func(p *Signing) { p.Message = "" }, func(p *Signing) { p.Message = "constant" }, func(p *Signing) { p.Message = "{{timestamp}}.{{nonce}}\r" },
		func(p *Signing) { p.Message += "{{secret.TEST}}" }, func(p *Signing) { p.Message += "{{timestamp" }, func(p *Signing) { p.Message += "}}" },
		func(p *Signing) { p.Message += strings.Repeat("{{host}}", 33) }, func(p *Signing) { p.Message += "{{body}}{{body}}" },
		func(p *Signing) { p.Message += strings.Repeat("X", 4100) }, func(p *Signing) { p.Message += "{{unknown}}" },
		func(p *Signing) { p.TimestampHeader = "" }, func(p *Signing) { p.TimestampFormat = "other" }, func(p *Signing) { p.NonceFormat = "other" },
		func(p *Signing) { p.NonceHeader = "Authorization" }, func(p *Signing) { p.TimestampHeader = "x-signature" },
		func(p *Signing) { p.Message = "{{target}}" }, func(p *Signing) { p.Message = "{{timestamp}}" },
		func(p *Signing) { p.SignatureHeader = "" }, func(p *Signing) { p.Algorithm = "md5" }, func(p *Signing) { p.KeyEncoding = "raw" },
		func(p *Signing) { p.Encoding = "case" }, func(p *Signing) { p.SignatureValue = "bad\nX-Bad: header" },
		func(p *Signing) { p.SignatureValue = "{{secret.AUTH}}.{{signature}}" },
		func(p *Signing) { p.SignatureValue = "{{signature}}{{signature}}" },
		func(p *Signing) { p.SignatureValue = "MAC " },
		func(p *Signing) { p.SignatureValue = " {{signature}}" },
		func(p *Signing) { p.SignatureValue = "{{signature}}/{{nonce}}/{{nonce}}" }, func(p *Signing) { p.SignatureValue = strings.Repeat("x", 513) + "{{signature}}" },
		func(p *Signing) { p.ClockPointer = "/epoch" }, func(p *Signing) { p.ClockPath = "/time" }, func(p *Signing) { p.ClockUnit = "s" },
	} {
		c := s.Clone()
		mutate(c.Action.Auth.Signing)
		if c.Validate() == nil {
			t.Errorf("invalid mutation accepted %d", i)
		}
	}
	for _, h := range []string{"Range", "If-None-Match", "sec-fetch-site", "Proxy-Connection", "Forwarded", "Content-Length", "Referer", "Host", "User-Agent", "X-a\nB", "Cookie", "origin", "Accept-Encoding", "Expect", "Upgrade", "Authorization: bad"} {
		c := s.Clone()
		c.Action.Auth.Signing.SignatureHeader = h
		if c.Validate() == nil {
			t.Error(h)
		}
	}
	for _, mutation := range []func(*Action){
		func(a *Action) { a.Request.URL = "http://example.invalid/doc" },
		func(a *Action) { a.Request.Follow = true }, func(a *Action) { a.Auth.Signing = nil },
		func(a *Action) { a.Auth.Type = "bearer" }, func(a *Action) { a.Auth.Header = "X-Key" },
		func(a *Action) {
			a.Output = &Output{Type: "file", RangePolicy: "unrecognized", SaveAs: "a.bin", MaxMB: 1}
		},
		func(a *Action) { a.Request.Headers = []Header{{Name: "x-noNce", Value: "previous"}} },
		func(a *Action) { a.Request.Headers = []Header{{Name: "X-Signature", Value: "{{secret.OTHER}}"}} },
	} {
		c := s.Clone()
		mutation(&c.Action)
		if c.Validate() == nil {
			t.Error("unsupported configuration accepted")
		}
	}
	if s.Validate() != nil {
		t.Fatal("clone changed source")
	}
}

func TestSigningClock(t *testing.T) {
	target, _ := url.Parse("https://example.invalid:9443/prefix/api/backup?omit=this")
	for _, p := range []string{"", "/", "../time", "./clock", "..", ".", "/a/../b", "/a/", "https://other.invalid/date", "//host/time", "/a//b", "/t%2Fime", "/time?key=a", "/x#1", "/time\\name", "/{{secret.T}}", "backup", strings.Repeat("a", 514)} {
		s := SigningProfiles()["api"]
		s.ClockPath = p
		if _, err := s.ClockURL(target); err == nil {
			t.Errorf("bad clock %q", p)
		}
	}
	for p, want := range map[string]string{"time": "/prefix/api/time", "/system/t": "/system/t", "clock/v1": "/prefix/api/clock/v1"} {
		s := SigningProfiles()["api"]
		s.ClockPath = p
		u, err := s.ClockURL(target)
		if err != nil || u != "https://example.invalid:9443"+want {
			t.Error(u, err)
		}
	}
	spec := signingSpec()
	spec.Action.Auth.Signing.ClockPath = "/system/clock"
	spec.Action.Auth.Signing.ClockPointer = "/clock/0/stamp"
	spec.Action.Auth.Signing.ClockUnit = "ms"
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	spec.Action.Request.URL = "https://example.invalid/system/clock?test=true"
	if spec.Validate() == nil {
		t.Fatal("clock must be independent")
	}
	target.Scheme = "http"
	if _, err := spec.Action.Auth.Signing.ClockURL(target); err == nil {
		t.Fatal("non HTTPS clock")
	}
}

func FuzzSigningRule(f *testing.F) {
	f.Add("{{nonce}}.{{timestamp}}", "X-Sig", "time", "")
	f.Add("{{timestamp}}.{{nonce}}", "Authorization", "/clock", "t={{timestamp}},n={{nonce}},s={{signature}}")
	f.Add("{{unknown}}", "Host", "//a", "bad")
	target, _ := url.Parse("https://example.invalid/prefix/api/events?q=redacted")
	f.Fuzz(func(t *testing.T, message, header, clock, headerValue string) {
		r := SigningProfiles()["api"]
		r.ClockPointer, r.ClockUnit = "/timestamp", "s"
		r.Message, r.SignatureHeader, r.ClockPath, r.SignatureValue = message, header, clock, headerValue
		if _, err := r.Compile(); err != nil {
			return
		}
		if u, err := r.ClockURL(target); err == nil {
			p, e := url.Parse(u)
			if e != nil || p.Scheme != target.Scheme || p.Host != target.Host || p.User != nil || p.RawQuery != "" {
				t.Fatal("cross-origin clock")
			}
		}
	})
}
