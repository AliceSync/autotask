package run

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
)

func TestSigV4AndChallengeVectors(t *testing.T) {
	// Independent fixtures calculated using Python hashlib and hmac.
	req, _ := http.NewRequest("GET", "https://sample.invalid/files/test%20doc?q=hello+world&a=2&a=1", nil)
	req.Header.Set("Range", "bytes=1-8")
	cfg := plan.Auth{Type: "aws4", AWS: &plan.AWS{Service: "s3", Region: "test-1", Access: "SAMPLE", Session: "fixture-token"}, Value: "fixture-key"}
	err := signAWS(req, "", cfg, time.Date(2023, 4, 18, 11, 22, 33, 0, time.UTC))
	if err != nil || req.Header.Get("Authorization") != "AWS4-HMAC-SHA256 Credential=SAMPLE/20230418/test-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date;x-amz-security-token, Signature=8e3a70c2de7762352712f922ff124497c7f49527d07c066374e273291c5d5c16" {
		t.Fatal(err, req.Header)
	}
	if got, e := awsQuery("a0=b&a=2&a=1&%21=1&a=&a=+&a%2Balone&b=%2B"); e != nil || got != "%21=1&a=&a=%20&a=1&a=2&a%2Balone=&a0=b&b=%2B" {
		t.Fatal(got, e)
	}
	if _, err := awsQuery("x=1&X-Amz-Signature=bad"); err == nil {
		t.Fatal("double signature")
	}
	req, _ = http.NewRequest("GET", "https://sample.invalid/dir/index.html", nil)
	fields, ok := digestFields(`Digest realm="service", nonce="NONCE", qop="auth", algorithm=SHA-256, opaque="q,\"x"`)
	b := plan.Auth{Type: "digest", Username: "tester", Value: "example"}
	h, e := digestHeader(b, fields, req, "event")
	if !ok || e != nil || !strings.Contains(h, `response="7dbf028759eea80817a9452a67a8b5d0457aaa69bdd1d88e1afbff4c25a9a647"`) || !strings.Contains(h, `opaque="q,\"x"`) {
		t.Fatal(h, e)
	}
	fields["algorithm"] = "MD5"
	if _, e := digestHeader(b, fields, req, "event"); e == nil {
		t.Fatal("silent downgrade")
	}
	b.DigestAlgorithm = "md5"
	if _, e := digestHeader(b, fields, req, "event"); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{`Basic realm="t"`, `Digest realm="x", nonce="n",nonce="dup"`, `Digest realm="unterminated`, `Digest realm="a" nonce="b"`} {
		if _, ok := digestFields(bad); ok {
			t.Fatal("invalid challenge", bad)
		}
	}
}
func pemKey(t *testing.T, k any) string {
	raw, e := x509.MarshalPKCS8PrivateKey(k)
	if e != nil {
		t.Fatal(e)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))
}

func TestJWTInterop(t *testing.T) {
	fixed := time.Unix(1712345678, 0)
	rsaKey, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	edPub, ed, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	for _, alg := range []string{"HS256", "HS384", "HS512", "RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"} {
		t.Run(alg, func(t *testing.T) {
			cfg := plan.JWT{Algorithm: alg, TTL: 200, Unique: true, KeyID: "test", Claims: `{"sub":"tenant","v":9007199254740993}`}
			key := strings.Repeat("k", 64)
			var ec *ecdsa.PrivateKey
			hash := map[string]crypto.Hash{"256": crypto.SHA256, "384": crypto.SHA384, "512": crypto.SHA512, "DSA": crypto.SHA256}[alg[2:]]
			switch alg[:2] {
			case "RS", "PS":
				key = pemKey(t, rsaKey)
			case "ES":
				curve := map[string]elliptic.Curve{"256": elliptic.P256(), "384": elliptic.P384(), "512": elliptic.P521()}[alg[2:]]
				ec, e = ecdsa.GenerateKey(curve, rand.Reader)
				if e != nil {
					t.Fatal(e)
				}
				key = pemKey(t, ec)
			case "Ed":
				key = pemKey(t, ed)
			}
			issue, err := newJWT(cfg, key)
			if err != nil {
				t.Fatal(err)
			}
			token, err := issue(fixed)
			if err != nil {
				t.Fatal(err)
			}
			another, _ := issue(fixed)
			if another == token {
				t.Fatal("jti reused")
			}
			parts := strings.Split(token, ".")
			if len(parts) != 3 {
				t.Fatal("format")
			}
			decode := func(s string) []byte {
				v, e := base64.RawURLEncoding.DecodeString(s)
				if e != nil {
					t.Fatal(e)
				}
				return v
			}
			header, payload, sig := string(decode(parts[0])), string(decode(parts[1])), decode(parts[2])
			if !strings.Contains(header, alg) || !strings.Contains(payload, `"exp":1712345878`) || !strings.Contains(payload, `"iat":1712345678`) || !strings.Contains(payload, "9007199254740993") {
				t.Fatal(header, payload)
			}
			input := []byte(parts[0] + "." + parts[1])
			h := hash.New()
			h.Write(input)
			d := h.Sum(nil)
			ok := false
			switch alg[:2] {
			case "HS":
				mac := hmac.New(hash.New, []byte(key))
				mac.Write(input)
				ok = hmac.Equal(sig, mac.Sum(nil))
			case "RS":
				ok = rsa.VerifyPKCS1v15(&rsaKey.PublicKey, hash, d, sig) == nil
			case "PS":
				ok = rsa.VerifyPSS(&rsaKey.PublicKey, hash, d, sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
			case "ES":
				n := (ec.Curve.Params().BitSize + 7) / 8
				ok = len(sig) == n*2 && ecdsa.Verify(&ec.PublicKey, d, new(big.Int).SetBytes(sig[:n]), new(big.Int).SetBytes(sig[n:]))
			case "Ed":
				ok = ed25519.Verify(edPub, input, sig)
			}
			if !ok {
				t.Fatal("JWT verification")
			}
		})
	}
	for _, v := range []struct{ alg, key string }{{"HS256", "short"}, {"ES256", pemKey(t, rsaKey)}, {"HS256", pemKey(t, ed)}, {"RS256", "text"}, {"EdDSA", pemKey(t, rsaKey)}} {
		if _, e := newJWT(plan.JWT{Algorithm: v.alg, TTL: 60}, v.key); e == nil {
			t.Fatal("invalid key")
		}
	}
}
func TestCredentialRequests(t *testing.T) {
	const secret = "test-only-key"
	var count atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		valid := false
		switch r.URL.Path {
		case "/cookie":
			c, e := r.Cookie("session")
			valid = e == nil && c.Value == secret
		case "/basic":
			user, pw, ok := r.BasicAuth()
			valid = ok && user == "alice-test" && pw == secret
		case "/query":
			valid = r.URL.RawQuery == "z=1&z=0&key="+secret+"%2B%26"
		case "/digest":
			body, _ := io.ReadAll(r.Body)
			if string(body) != "content" {
				t.Error("body lost")
			}
			value := r.Header.Get("Authorization")
			if value == "" {
				w.Header().Set("WWW-Authenticate", `Digest realm="edge", nonce="NN", qop="auth,auth-int", algorithm=SHA-256-sess`)
				w.WriteHeader(401)
				return
			}
			v, ok := digestFields(value)
			h := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
			x := h(h("alice-test:edge:"+secret) + ":NN:" + v["cnonce"])
			y := h("POST:/digest?z=1&z=0:" + h("content"))
			valid = ok && v["response"] == h(x+":NN:00000001:"+v["cnonce"]+":auth-int:"+y)
		case "/jwt":
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			parts := strings.Split(token, ".")
			if len(parts) != 3 {
				t.Error("JWT")
				return
			}
			mac := hmac.New(sha256.New, []byte(strings.Repeat(secret, 4)))
			mac.Write([]byte(parts[0] + "." + parts[1]))
			valid = base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) == parts[2]
		}
		if !valid {
			w.WriteHeader(401)
		}
		io.WriteString(w, secret)
	}))
	defer s.Close()
	r, _ := testArchive(t, s)
	for _, b := range []plan.Auth{
		{Type: "cookie", Parameter: "session", Value: secret},
		{Type: "basic", Username: "alice-test", Value: secret},
		{Type: "basic", Value: "alice-test:" + secret},
		{Type: "query", Parameter: "key", Value: secret + "+&"},
		{Type: "digest", Username: "alice-test", Value: secret},
		{Type: "jwt", JWT: &plan.JWT{Algorithm: "HS256", TTL: 120}, Value: strings.Repeat(secret, 4)},
	} {
		b.SecretRef = "{{secret.TEST}}"
		a := plan.Action{Type: "http", Request: &plan.Request{URL: s.URL + "/" + b.Type + "?z=1&z=0", Method: "POST", Body: "content", Expect: "200", Preview: true}, Auth: &b}
		out, e := r.Do(context.Background(), a)
		raw, _ := json.Marshal([]any{out, a})
		if e != nil || out.Output != "" || strings.Contains(string(raw), secret) {
			t.Fatal(b.Type, e)
		}
	}
	if count.Load() != 7 {
		t.Fatal("request count", count.Load())
	}
}

func TestExchangeAndOriginCertificate(t *testing.T) {
	const secret = "fixture-password"
	var originCount atomic.Int32
	root := x509.NewCertPool()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) != 1 || r.Header.Get("X-Task") != "one" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("wrong origin credentials")
			w.WriteHeader(403)
			return
		}
		originCount.Add(1)
		io.WriteString(w, "ok")
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	defer srv.Close()
	root.AddCert(srv.Certificate())
	token := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) != 0 || r.Method != "POST" || r.Header.Get("X-Task") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credential leaked to token endpoint")
		}
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		switch r.URL.Path {
		case "/client":
			id, pw, ok := r.BasicAuth()
			if !ok || id != "client+1" || pw != secret || form.Get("grant_type") != "client_credentials" || form.Get("scope") != "read write" {
				t.Error("client parameters")
			}
		case "/refresh":
			if form.Get("client_secret") != secret || form.Get("client_id") != "client 1" || form.Get("refresh_token") != "fixture-refresh" {
				t.Error("refresh")
			}
		case "/public":
			if form.Get("client_secret") != "" || form.Get("refresh_token") != secret {
				t.Error("public")
			}
		case "/json":
			if string(raw) != `{"key":"fixture-password"}` {
				t.Error("json")
			}
			io.WriteString(w, `{"data":{"value":"fixture-token"}}`)
			return
		case "/form":
			if form.Get("p") != secret {
				t.Error("form")
			}
		case "/dup":
			io.WriteString(w, `{"access_token":"fixture-token","access_token":"bad"}`)
			return
		case "/fail":
			w.WriteHeader(401)
			io.WriteString(w, secret)
			return
		case "/redirect":
			http.Redirect(w, r, "/never", 307)
			return
		case "/giant":
			io.WriteString(w, strings.Repeat("x", 300<<10))
			return
		default:
			t.Error("unexpected path")
		}
		io.WriteString(w, `{"access_token":"fixture-token","token_type":"Bearer","refresh_token":"ignore-only"}`)
	}))
	token.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	token.StartTLS()
	defer token.Close()
	root.AddCert(token.Certificate())
	clientKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cert := &x509.Certificate{SerialNumber: big.NewInt(9), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, _ := x509.CreateCertificate(rand.Reader, cert, cert, &clientKey.PublicKey, clientKey)
	id := &plan.Identity{CertRef: "{{secret.CRT}}", KeyRef: "{{secret.KEY}}", Cert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), Key: pemKey(t, clientKey)}
	runner := Runner{AllowPrivate: true, Roots: root, Pool: NewDownloadPool(1)}
	for _, profile := range []string{"standard", "firefox"} {
		if profile != "standard" && !HasUTLS {
			continue
		}
		for _, route := range []string{"client", "refresh", "public", "json", "form", "dup", "fail", "giant", "redirect"} {
			before := originCount.Load()
			cfg := &plan.Exchange{URL: token.URL + "/" + route, Grant: "client_credentials", ClientID: "client 1", Scope: "read write"}
			b := &plan.Auth{Type: "oauth2", Value: secret, SecretRef: "{{secret.PASSWORD}}", Exchange: cfg}
			switch route {
			case "refresh":
				cfg.Grant = "refresh_token"
				cfg.ClientAuth = "body"
				cfg.RefreshRef = "{{secret.REFRESH}}"
				cfg.Refresh = "fixture-refresh"
			case "public":
				cfg.Grant = "refresh_token"
				cfg.ClientAuth = "none"
			case "json":
				b.Type = "exchange"
				b.Exchange = &plan.Exchange{URL: cfg.URL, ContentType: "application/json", Body: `{"key":{{json:secret}}}`, Pointer: "/data/value"}
			case "form":
				b.Type = "exchange"
				b.Exchange = &plan.Exchange{URL: cfg.URL, ContentType: "application/x-www-form-urlencoded", Body: "p={{url:secret}}"}
			}
			a := plan.Action{Type: "http", Request: &plan.Request{URL: srv.URL, Method: "GET", TLS: profile, Headers: []plan.Header{{Name: "X-Task", Value: "one"}}, Expect: "200"}, Auth: b, Identity: id}
			v, e := runner.Do(context.Background(), a)
			should := route == "client" || route == "refresh" || route == "public" || route == "json" || route == "form"
			if (e == nil) != should || should != (originCount.Load() > before) || strings.Contains(fmt.Sprint(e), secret) || v.Output != "" {
				t.Fatal(route, profile, e)
			}
		}
	}
}

func TestTokenPlacements(t *testing.T) {
	const token = "local-value+&="
	var issued, served atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/issue" {
			issued.Add(1)
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.RawQuery != "" {
				t.Error("unexpected exchange metadata")
			}
			io.WriteString(w, `{"data":{"token":"local-value+&="}}`)
			return
		}
		served.Add(1)
		var value string
		switch r.URL.Path {
		case "/query":
			value = r.URL.Query().Get("access_token")
			if !strings.HasPrefix(r.URL.RawQuery, "k=1&k=0&access_token=") || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("incorrect query")
			}
		case "/cookie":
			c, e := r.Cookie("access_token")
			if e != nil || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "k=1&k=0" {
				t.Error("incorrect cookie")
				return
			}
			value = c.Value
		case "/header":
			value = strings.TrimPrefix(r.Header.Get("X-Service"), "Token ")
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.RawQuery != "k=1&k=0" {
				t.Error("incorrect header")
			}
		default:
			t.Error("unexpected request")
		}
		if r.Header.Get("X-Source") == "jwt" {
			if strings.Count(value, ".") != 2 {
				t.Error("missing signed jwt")
			}
		} else if value != token {
			t.Error("missing exchange token")
		}
		io.WriteString(w, value)
	}))
	defer s.Close()
	r, _ := testArchive(t, s)
	for _, kind := range []string{"jwt", "exchange"} {
		for _, target := range []string{"query", "cookie", "header"} {
			b := &plan.Auth{Type: kind, Value: strings.Repeat("test-only-fixture", 3), SecretRef: "{{secret.TEST}}", Placement: target}
			if target == "header" {
				b.Header = "X-Service"
				b.Prefix = "Token "
			} else {
				b.Parameter = "access_token"
			}
			if kind == "jwt" {
				b.JWT = &plan.JWT{Algorithm: "HS256", TTL: 90}
			} else {
				b.Exchange = &plan.Exchange{URL: s.URL + "/issue", ContentType: "application/json", Body: `{"key":{{json:secret}}}`, Pointer: "/data/token"}
			}
			a := plan.Action{Type: "http", Request: &plan.Request{URL: s.URL + "/" + target + "?k=1&k=0", Method: "GET", Headers: []plan.Header{{Name: "X-Source", Value: kind}}, Preview: true, Expect: "200"}, Auth: b}
			got, e := r.Do(context.Background(), a)
			body, _ := json.Marshal([]any{a, got})
			if e != nil || got.Output != "" || strings.Contains(string(body), token) || strings.Contains(string(body), "local-value") || strings.Contains(string(body), b.Value) || !strings.HasSuffix(a.Request.URL, "?k=1&k=0") {
				t.Fatal(kind, target, e)
			}
		}
	}
	if issued.Load() != 3 || served.Load() != 6 {
		t.Fatal(issued.Load(), served.Load())
	}
}
