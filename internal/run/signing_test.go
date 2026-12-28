package run

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
)

func TestSigningPreview(t *testing.T) {
	for _, r := range plan.SigningProfiles() {
		p, err := PreviewSigning(r)
		if err != nil {
			t.Fatal(err)
		}
		mac := hmac.New(sha256.New, []byte("autotask-demo-key"))
		mac.Write([]byte(p.Message))
		hexMAC := hex.EncodeToString(mac.Sum(nil))
		want := hexMAC
		if r.SignatureValue != "" {
			want = strings.ReplaceAll(strings.ReplaceAll(r.SignatureValue, "{{signature}}", hexMAC), "{{timestamp}}", "1700000000")
		}
		if p.Header.Get(r.SignatureHeader) != want {
			t.Fatal("wrong preview")
		}

	}
	r := plan.SigningProfiles()["api"]
	r.Message = "{{timestamp}} {{nonce}} {{method}} {{host}} {{path}}?{{query}} {{content_type}} {{body}} {{body_sha256}}"
	r.NonceFormat, r.TimestampFormat = "uuid", "rfc3339"
	r.Algorithm, r.KeyEncoding, r.Encoding = "sha384", "hex", "base64url"
	p, err := PreviewSigning(r)
	if err != nil {
		t.Fatal(err)
	}
	expected := fmt.Sprintf("2023-11-14T22:13:20Z 00010203-0405-4607-8809-0a0b0c0d0e0f POST example.invalid /api/events?tag=A%%2FB&n=2 application/json %s %x", p.Body, sha256.Sum256([]byte(p.Body)))
	if p.Message != expected {
		t.Fatal(p.Message)
	}
	mac := hmac.New(sha512.New384, []byte("autotask-demo-key"))
	io.WriteString(mac, expected)
	if p.Header.Get("X-Signature") != base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("non-standard Base64URL")
	}
	r.Message = "{{timestamp}} {{nonce}} {{range}}"
	r.NonceFormat, r.TimestampFormat, r.Encoding, r.KeyEncoding = "base64url", "unix_ms", "hex-upper", "base64"
	p, err = PreviewSigning(r)
	if err != nil || p.Message != "1700000000123 AAECAwQFBgcICQoLDA0ODw bytes=0-1023" {
		t.Fatal(p.Message, err)
	}
	mac.Reset()
	mac.Write([]byte(p.Message))
	if p.Header.Get("X-Signature") != strings.ToUpper(hex.EncodeToString(mac.Sum(nil))) {
		t.Fatal("non-standard hex")
	}
	r.Message = "{{secret.KEY}}"
	if _, err = PreviewSigning(r); err == nil {
		t.Fatal("unexpected preview")
	}
}

func TestSigningClockStrict(t *testing.T) {
	rule := plan.SigningProfiles()["api"]
	rule.ClockPointer, rule.ClockPath, rule.ClockUnit = "/timestamp", "time", "s"
	for _, raw := range []string{
		"null", `{"timestamp":true}`, `{"timestamp":"0"}`, `{"timestamp":"1.5"}`, `{"timestamp":"+77"}`,
		`{"timestamp":-1}`, `{"timestamp":1.0}`, `{"timestamp":1e5}`, `{"timestamp":2,"timestamp":3}`,
		`{"timestamp":17}{}`, `{"timestamp":253402300800}`, `{"timestamp":"999999999999999999"}`,
	} {
		if _, err := readClock([]byte(raw), rule); err == nil {
			t.Error(raw)
		}
	}
	rule.ClockUnit = "ms"
	raw := []byte(`{"timestamp":"1700000000123"}`)
	if v, err := readClock(raw, rule); err != nil || v.UnixMilli() != 1700000000123 {
		t.Fatal(v, err)
	}
	if _, err := readClock([]byte(`{"timestamp":"253402300800000"}`), rule); err == nil {
		t.Error("too large")
	}
	for _, tc := range []struct{ kind, value string }{{"hex", "00xz"}, {"base64", "AB=="}, {"base64", "b2s=\n"}, {"text", strings.Repeat("K", 16385)}, {"text", ""}} {
		rule.KeyEncoding = tc.kind
		if _, err := newSigner(rule, tc.value, ""); err == nil {
			t.Error("invalid key accepted")
		}
	}
	target, _ := url.Parse("https://other.invalid/never")
	tr := signingTransport{host: "expected.invalid"}
	if _, err := tr.RoundTrip(&http.Request{URL: target}); err != errRedirect {
		t.Fatal("origin guard missing")
	}
}

func TestSigningHTTP(t *testing.T) {
	const secret = "synthetic-local-signing-secret"
	const body = `{"test":"非 ASCII + {{nonce}}","value":42}`
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2_%t", h2), func(t *testing.T) {
			var clock, calls atomic.Int32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if (r.ProtoMajor == 2) != h2 {
					t.Error("unexpected protocol")
				}
				if r.URL.Path == "/v1/clock" {
					clock.Add(1)
					if r.Method != "GET" || r.RequestURI != "/v1/clock" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Test-Id") != "" || r.Header.Get("X-Client-Time") != "" || r.ContentLength != 0 {
						t.Error("leaked metadata to clock endpoint")
					}
					io.WriteString(w, `{"data":[{"epoch":"1700000000123"}]}`)
					return
				}
				calls.Add(1)
				got, err := io.ReadAll(r.Body)
				if err != nil || string(got) != body || r.Method != "POST" || r.RequestURI != "/v1/a%2Fb?x=a+b&x=%2F&empty=" || r.Header.Get("Cookie") != "stub" || r.Header.Get("X-Test-Id") != "demo" {
					t.Error("wire request differs from configuration")
				}
				stamp := r.Header.Get("X-Client-Time")
				ms, err := strconv.ParseInt(stamp, 10, 64)
				if err != nil || ms < 1700000000123 || ms > 1700000010123 {
					t.Error("clock conversion failed")
				}
				n := r.Header.Get("X-Salt")
				if b, err := base64.RawURLEncoding.DecodeString(n); err != nil || len(b) != 16 {
					t.Error("nonce")
				}
				msg := strings.Join([]string{r.Method, r.Host, r.URL.EscapedPath(), r.URL.RawQuery, r.RequestURI, stamp, n, r.Header.Get("Content-Type"), string(got), fmt.Sprintf("%x", sha256.Sum256(got))}, "\n")
				mac := hmac.New(sha512.New, []byte(secret))
				mac.Write([]byte(msg))
				want := "HMAC " + base64.StdEncoding.EncodeToString(mac.Sum(nil))
				if !hmac.Equal([]byte(want), []byte(r.Header.Get("Authorization"))) || strings.Contains(fmt.Sprint(r.Header), secret) {
					t.Error("wire signature")
				}
				io.WriteString(w, "test-response")
			}))
			srv.EnableHTTP2 = h2
			srv.StartTLS()
			defer srv.Close()
			runner, _ := testArchive(t, srv)
			rule := plan.Signing{Algorithm: "sha512", KeyEncoding: "base64", Encoding: "base64", SignatureHeader: "Authorization", SignatureValue: "HMAC {{signature}}",
				ClockPath: "clock", ClockPointer: "/data/0/epoch", ClockUnit: "ms", TimestampFormat: "unix_ms", TimestampHeader: "X-Client-Time", NonceFormat: "base64url", NonceHeader: "X-Salt",
				Message: "{{method}}\n{{host}}\n{{path}}\n{{query}}\n{{target}}\n{{timestamp}}\n{{nonce}}\n{{content_type}}\n{{body}}\n{{body_sha256}}"}
			a := plan.Action{Type: "http", Request: &plan.Request{URL: srv.URL + "/v1/a%2Fb?x=a+b&x=%2F&empty=", Method: "POST", Expect: "200", Body: body, Headers: []plan.Header{{Name: "X-Test-Id", Value: "demo"}, {Name: "Content-Type", Value: "application/json"}, {Name: "Cookie", Value: "stub"}}, Preview: true, Contains: "test-response"},
				Auth: &plan.Auth{Type: "hmac", Signing: &rule, Value: base64.StdEncoding.EncodeToString([]byte(secret)), SecretRef: "{{secret.LOCAL}}"}}
			v, err := runner.Do(context.Background(), a)
			if err != nil || v.HTTPStatus != 200 || v.Output != "" || clock.Load() != 1 || calls.Load() != 1 {
				t.Fatal(v, err)
			}
			a.Auth.Value = "bad base64!"
			if _, err = runner.Do(context.Background(), a); err == nil || clock.Load() != 1 || calls.Load() != 1 || strings.Contains(err.Error(), a.Auth.Value) {
				t.Fatal("invalid key disclosed or sent")
			}
		})
	}
}

func TestSigningSplit(t *testing.T) {
	data := partsFixture(2<<20 + 401)
	for _, mode := range []string{"parts", "fallback", "chrome"} {
		if mode == "chrome" && !HasUTLS {
			continue
		}
		t.Run(mode, func(t *testing.T) {
			var retry atomic.Bool
			var clock, requests atomic.Int32
			var used sync.Map
			const key = "split-local-only"
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/time" {
					clock.Add(1)
					if r.Header.Get("X-Signature") != "" || r.Header.Get("Range") != "" {
						t.Error("dirty clock request")
					}
					io.WriteString(w, `{"t":1700000000}`)
					return
				}
				requests.Add(1)
				part := r.Header.Get("Range")
				nonce := r.Header.Get("X-Nonce")
				if _, dup := used.LoadOrStore(nonce, true); dup || len(nonce) != 32 {
					t.Error("duplicate or missing nonce")
				}
				msg := strings.Join([]string{r.Header.Get("X-Timestamp"), nonce, r.Method, r.RequestURI, part}, "|")
				mac := hmac.New(sha256.New, []byte(key))
				mac.Write([]byte(msg))
				want := hex.EncodeToString(mac.Sum(nil))
				if r.Header.Get("X-Signature") != want {
					t.Error("part signature mismatch")
				}
				if part != "" && mode == "fallback" {
					w.WriteHeader(416)
					return
				}
				if part == "bytes=0-1048575" && retry.CompareAndSwap(false, true) {
					w.WriteHeader(503)
					return
				}
				w.Header().Set("ETag", `"v2"`)
				http.ServeContent(w, r, "test.bin", time.Time{}, bytes.NewReader(data))
			}))
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()
			runner, _ := testArchive(t, srv)
			runner.Downloads = t.TempDir()
			runner.Pool.Resize(2)
			d := partRequest(srv.URL + "/file?x=case")
			if mode == "chrome" {
				d.TLS = "chrome"
			}
			rule := plan.SigningProfiles()["api"]
			rule.Message = "{{timestamp}}|{{nonce}}|{{method}}|{{target}}|{{range}}"
			rule.ClockPath, rule.ClockPointer, rule.ClockUnit = "/time", "/t", "s"
			a := plan.Action{Type: "http", Request: &d.Request, Output: &d.Output, Auth: &plan.Auth{Type: "hmac", SecretRef: "{{secret.K}}", Signing: &rule, Value: key}}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			result, err := runner.Do(ctx, a)
			if err != nil || result.Transfer.Active != 0 || runner.Pool.Used() != 0 || clock.Load() != 1 {
				t.Fatal(result, err)
			}
			checkSaved(t, runner, data)
			if mode == "fallback" {
				if result.Transfer.Fallback == "" || requests.Load() != 2 {
					t.Error("unexpected fallback")
				}
			} else if result.Transfer.Retries != 1 || result.Transfer.Completed != 3 || requests.Load() != 5 {
				t.Error("unexpected transfer", result.Transfer, requests.Load())
			}
		})
	}
}

func TestSigningFeedAndArchive(t *testing.T) {
	var calls atomic.Int32
	var seen sync.Map
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := calls.Add(1)
		nonce := r.Header.Get("X-Nonce")
		if _, exists := seen.LoadOrStore(nonce, true); exists || nonce == "" {
			t.Error("nonce reused")
		}
		stamp, e := strconv.ParseInt(r.Header.Get("X-Timestamp"), 10, 64)
		if e != nil || time.Since(time.Unix(stamp, 0)).Abs() > time.Minute {
			t.Error("local clock")
		}
		if i == 2 {
			if r.Header.Get("If-None-Match") != `"v1"` {
				t.Error("missed stable conditional scope")
			}
			w.WriteHeader(304)
			return
		}
		if r.Header.Get("If-None-Match") != "" {
			t.Error("reused stale validator")
		}
		w.Header().Set("ETag", `"v1"`)
		io.WriteString(w, "<rss><channel><item><title>ok</title></item></channel></rss>")
	}))
	defer srv.Close()
	runner, src := testArchive(t, srv)
	rule := plan.SigningProfiles()["api"]
	a := plan.Action{Type: "http", Request: &plan.Request{Method: "GET", URL: srv.URL + "/rss", Expect: "200", TaskID: src.TaskID, RunID: src.RunID},
		Auth:      &plan.Auth{Type: "hmac", Signing: &rule, Value: src.SigningKey, SecretRef: src.SecretRef},
		Processor: &plan.Processor{Type: "feed"}, Output: &plan.Output{Type: "inbox", FirstLimit: 5}}
	v, err := runner.Do(context.Background(), a)
	if err != nil || v.Poll == nil || v.Poll.Total != 1 {
		t.Fatal(v, err)
	}
	ctx := WithValidators(context.Background(), v.Poll.Validators)
	v, err = runner.Do(ctx, a)
	if err != nil || v.HTTPStatus != 304 {
		t.Fatal(v, err)
	}
	a.Auth.Value = "rotated-key"
	v, err = runner.Do(ctx, a)
	if err != nil || v.HTTPStatus != 200 {
		t.Fatal(v, err)
	}
	a.Auth.Value = src.SigningKey
	rule.Encoding = "base64"
	v, err = runner.Do(ctx, a)
	if err != nil || v.HTTPStatus != 200 {
		t.Fatal(v, err)
	}
	a.Processor = nil
	a.Output = &plan.Output{Type: "archive", MaxMB: 1}
	v, err = runner.Do(ctx, a)
	if err != nil || !strings.HasSuffix(v.File, "/payload.bin") {
		t.Fatal(v, err)
	}
	receiptFile := filepath.Join(filepath.Dir(runner.Archives), filepath.Dir(v.File), "receipt.json")
	b, err := os.ReadFile(receiptFile)
	if err != nil || bytes.Contains(b, []byte(src.SigningKey)) || bytes.Contains(b, []byte("X-Signature")) || !bytes.Contains(b, []byte(httpArchive)) {
		t.Fatal("receipt contained runtime signing state")
	}
}

func TestSigningCombinedHeaders(t *testing.T) {
	r := plan.SigningProfiles()["combined"]
	r.Message = "{{timestamp}}.{{nonce}}.{{body}}"
	r.SignatureValue = "t={{timestamp}},n={{nonce}},v1={{signature}}"
	r.NonceFormat = "hex"
	const key = "local-combined-header-fixture"
	var seen sync.Map
	var got atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, err := io.ReadAll(req.Body)
		parts := strings.Split(req.Header.Get("X-Webhook-Signature"), ",")
		if err != nil || len(parts) != 3 || req.Header.Get("X-Nonce") != "" || req.Header.Get("X-Timestamp") != "" {
			t.Error("unwanted headers")
			w.WriteHeader(401)
			return
		}
		tm := strings.TrimPrefix(parts[0], "t=")
		nonce := strings.TrimPrefix(parts[1], "n=")
		if _, used := seen.LoadOrStore(nonce, true); used || len(nonce) != 32 {
			t.Error("nonce not generated independently")
		}
		mac := hmac.New(sha256.New, []byte(key))
		io.WriteString(mac, tm+"."+nonce+".")
		mac.Write(raw)
		if !hmac.Equal([]byte(parts[2]), []byte("v1="+hex.EncodeToString(mac.Sum(nil)))) {
			t.Error("combined signature mismatch")
		}
		got.Add(1)
		w.WriteHeader(204)
	}))
	defer srv.Close()
	runner, _ := testArchive(t, srv)
	a := plan.Action{Type: "http", Request: &plan.Request{Method: "POST", URL: srv.URL, Body: "sample", Expect: "204"}, Auth: &plan.Auth{Type: "hmac", Signing: &r, SecretRef: "{{secret.AUTH}}", Value: key}}
	for range 3 {
		if v, err := runner.Do(context.Background(), a); err != nil || v.HTTPStatus != 204 {
			t.Error(v, err)
		}
	}
	if got.Load() != 3 {
		t.Fatal("combined endpoint count")
	}
	for _, bad := range []string{"test={{signature}}", "t={{timestamp}},v1={{signature}}", "t={{timestamp}},n={{nonce}},v1={{signature}},secret={{body}}"} {
		r.SignatureValue = bad
		if _, err := r.Compile(); err == nil {
			t.Error(bad)
		}
	}
}
