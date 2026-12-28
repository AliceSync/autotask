package plan

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const authRef = "{{secret.PRIMARY}}"

func credentialPlan(b Auth) Spec {
	b.SecretRef = authRef
	s := Spec{Name: "credential", Action: Action{Type: "http", Request: &Request{URL: "https://example.invalid/a?id=7"}, Auth: &b}}
	s.Defaults()
	return s
}

func TestAuthenticationModel(t *testing.T) {
	url := "https://auth.invalid/token"
	cases := []Auth{
		{Type: "digest", Username: "sample", DigestAlgorithm: "sha512-256"},
		{Type: "basic"}, {Type: "query", Parameter: "key"}, {Type: "cookie", Parameter: "session"},
		{Type: "jwt", Placement: "cookie", Parameter: "id_token", JWT: &JWT{Algorithm: "PS384", TTL: 300, Unique: true, Claims: `{"aud":["a","b"],"n":12345678901234567890}`}},
		{Type: "oauth2", Placement: "query", Parameter: "access_token", Exchange: &Exchange{URL: url, Grant: "refresh_token", ClientID: "mobile", ClientAuth: "none"}},
		{Type: "oauth2", Header: "X-Token", Exchange: &Exchange{URL: url, Grant: "client_credentials", ClientID: "reports", ClientAuth: "body"}},
		{Type: "oauth2", Prefix: "Token ", Exchange: &Exchange{URL: url, Grant: "refresh_token", ClientID: "reports", RefreshRef: "{{secret.REFRESH}}"}},
		{Type: "exchange", Exchange: &Exchange{URL: url, ContentType: "application/json", Body: `{"key":{{json:secret}}}`, Pointer: "/a~1b/value"}},
		{Type: "exchange", Exchange: &Exchange{URL: url, ContentType: "application/x-www-form-urlencoded", Body: "a={{url:secret}}"}},
		{Type: "exchange", Exchange: &Exchange{URL: url, ContentType: "application/json", Body: "{{secret}}"}},
		{Type: "aws4", AWS: &AWS{AccessRef: "{{secret.ACCESS}}", SessionRef: "{{secret.SESSION}}", Service: "s3", Region: "test-1"}},
	}
	for _, b := range cases {
		s := credentialPlan(b)
		s.Action.Identity = &Identity{CertRef: "{{secret.CERT}}", KeyRef: "{{secret.KEY}}"}
		if err := s.Validate(); err != nil {
			t.Fatalf("%s: %v", b.Type, err)
		}
		want := []string{"CERT", "KEY", "PRIMARY"}
		if b.Exchange != nil && b.Exchange.RefreshRef != "" {
			want = append(want, "REFRESH")
		}
		if b.AWS != nil {
			want = append(want, "ACCESS", "SESSION")
		}
		slices.Sort(want)
		if got := s.SecretNames(); !slices.Equal(got, want) {
			t.Fatalf("names %v != %v", got, want)
		}
		probe := s.Clone()
		a, err := s.Render(Variables{Time: time.Unix(1, 0), Secrets: func(k string) (string, bool) { return "private-test-" + k, true }})
		if err != nil || !strings.HasPrefix(a.Auth.Value, "private-test-") || a.Identity.Cert == "" {
			t.Fatal(err)
		}
		if err := probe.Ready(Capabilities{}, func(k string) bool { return k != "CERT" }); err == nil {
			t.Fatal("missing reference")
		}
		if probe.Action.Identity == a.Identity || probe.Action.Auth == a.Auth || s.Action.Identity.Cert != "" || s.Action.Auth.Value != "" {
			t.Fatal("shared secrets")
		}
		if b.Exchange != nil && (b.Exchange == a.Auth.Exchange || b.Exchange == probe.Action.Auth.Exchange || b.Exchange.Refresh != "") {
			t.Fatal("shared exchange")
		}
		if b.AWS != nil && (a.Auth.AWS.Access == "" || b.AWS.Access != "" || b.AWS == probe.Action.Auth.AWS) {
			t.Fatal("shared AWS config")
		}
		raw, err := json.Marshal(a)
		if err != nil || strings.Contains(string(raw), "private-test-") {
			t.Fatal("leaked value")
		}
	}
}

func TestBadCredentialCombinations(t *testing.T) {
	base := credentialPlan(Auth{Type: "oauth2", Exchange: &Exchange{URL: "https://auth.invalid/token", ClientID: "test", Grant: "client_credentials"}})
	for i, bad := range []func(*Action){
		func(a *Action) { a.Auth.Type = "header" },
		func(a *Action) { a.Auth.SecretRef = "plaintext" },
		func(a *Action) { a.Auth.Exchange = nil },
		func(a *Action) { a.Auth.Exchange.ClientAuth = "none" },
		func(a *Action) { a.Auth.Exchange.ClientAuth = "unknown" },
		func(a *Action) { a.Auth.Exchange.Grant = "password" },
		func(a *Action) { a.Auth.Exchange.ClientID = "x\r\n" },
		func(a *Action) { a.Auth.Exchange.ClientID = "" },
		func(a *Action) { a.Auth.Exchange.URL = "http://auth.invalid/token" },
		func(a *Action) { a.Auth.Exchange.URL = "https://u:p@auth.invalid/token" },
		func(a *Action) { a.Auth.Exchange.URL += "?key=abc" },
		func(a *Action) { a.Auth.Exchange.URL += "/{{id}}" },
		func(a *Action) { a.Auth.Exchange.Pointer = "/access~2key" },
		func(a *Action) { a.Auth.Exchange.Grant = "refresh_token" },
		func(a *Action) { a.Auth.Exchange.RefreshRef = authRef },
		func(a *Action) { a.Auth.Header = "Range" },
		func(a *Action) { a.Auth.Prefix = "Token\n" },
		func(a *Action) { a.Auth.Placement = "query" },
		func(a *Action) { a.Auth.Placement = "body" },
		func(a *Action) { a.Auth.Placement = "cookie"; a.Auth.Parameter = "a"; a.Auth.Prefix = "token " },
		func(a *Action) { a.Auth.Placement = "query"; a.Auth.Parameter = "id" },
		func(a *Action) { a.Request.Follow = true },
		func(a *Action) { a.Request.Headers = []Header{{"Authorization", authRef}} },
		func(a *Action) { a.Request.URL = "http://origin.invalid" },
		func(a *Action) { a.Identity = &Identity{KeyRef: "x"} },
	} {
		s := base.Clone()
		bad(&s.Action)
		if s.Validate() == nil {
			t.Fatalf("accepted invalid OAuth case %d", i)
		}
	}
	for i, b := range []Auth{
		{Type: "unknown"}, {Type: "basic", Username: "x:y"}, {Type: "basic", Placement: "header"},
		{Type: "digest", DigestAlgorithm: "unsupported"}, {Type: "query", Parameter: "id"},
		{Type: "cookie", Parameter: "a;b"}, {Type: "jwt"}, {Type: "jwt", JWT: &JWT{Algorithm: "none", TTL: 1}},
		{Type: "jwt", JWT: &JWT{Algorithm: "EdDSA", TTL: 0}},
		{Type: "jwt", JWT: &JWT{Algorithm: "EdDSA", TTL: 120, Claims: `{"exp":null}`}},
		{Type: "jwt", JWT: &JWT{Algorithm: "EdDSA", TTL: 120, Claims: `{"iss":"x","iss":"y"}`}},
		{Type: "jwt", JWT: &JWT{Algorithm: "EdDSA", TTL: 120, Claims: `{"jti":"y"}`, Unique: true}},
		{Type: "jwt", JWT: &JWT{Algorithm: "EdDSA", TTL: 120, Claims: `{"x":"{{secret.Y}}"}`}},
		{Type: "jwt", JWT: &JWT{Algorithm: "EdDSA", TTL: 120, Claims: `[]`}},
		{Type: "aws4", AWS: &AWS{AccessRef: "plaintext", Service: "s3", Region: "test-1"}},
		{Type: "exchange", Exchange: &Exchange{URL: "https://auth.invalid", ContentType: "application/json", Body: `{"id":1,"id":{{json:secret}}}`}},
		{Type: "exchange", Exchange: &Exchange{URL: "https://auth.invalid", ContentType: "application/json", Body: `{"key":"{{json:secret}}"}`}},
		{Type: "exchange", Exchange: &Exchange{URL: "https://auth.invalid", ContentType: "application/json", Body: `{"key":"public"}`}},
		{Type: "exchange", Exchange: &Exchange{URL: "https://auth.invalid", ContentType: "application/x-www-form-urlencoded", Body: `key=%x&v={{url:secret}}`}},
		{Type: "exchange", Exchange: &Exchange{URL: "https://auth.invalid", ContentType: "text/plain", Body: "{{secret}}"}},
	} {
		if credentialPlan(b).Validate() == nil {
			t.Errorf("accepted invalid credential %d %s", i, b.Type)
		}
	}
}
