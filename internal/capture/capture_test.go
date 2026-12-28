package capture

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestImport(t *testing.T) {
	for _, tc := range []struct{ src, format, method, endpoint, body string }{
		{"curl 'https://example.invalid/test?x=1&y=2' \\\n  -H 'x-app: Test' -H 'authorization: Bearer secret-example' --data-raw '{\"q\":\"abc\"}' --compressed", "cURL", "POST", "https://example.invalid/test?x=1&y=2", `{"q":"abc"}`},
		{`curl -XPUT -H'Accept: application/json' --json='{"a":"b","password":"secret-example"}' https://example.invalid/path`, "cURL", "PUT", "https://example.invalid/path", `{"a":"b","password":"REDACTED"}`},
		{`curl https://example.invalid -G --data-urlencode 'q=hi there' -b secret-example -k`, "cURL", "GET", "https://example.invalid?q=hi+there", ""},
		{`curl "https://example.invalid" --data-raw $'foo\nbar'`, "cURL", "POST", "https://example.invalid", "foo\nbar"},
		{"POST /abc?key=secret-example HTTP/1.1\r\nHost: example.invalid\r\nX-Test: 1\r\nCookie: secret-example\r\nContent-Length: 2\r\n\r\nab", "HTTP", "POST", "https://example.invalid/abc?key=REDACTED", "ab"},
		{":method: GET\n:scheme: https\n:authority: example.invalid\n:path: /abc\nCookie: secret-example\n", "HTTP", "GET", "https://example.invalid/abc", ""},
		{`await fetch("https://example.invalid", {"headers":{"x-test":"v","cookie":"secret-example"},"method":"PATCH","body":"a=b&token=secret-example"});`, "Fetch", "PATCH", "https://example.invalid", "a=b&token=REDACTED"},
		{`{"log":{"entries":[{"request":{"url":"https://example.invalid","method":"POST","headers":[{"name":"X-API-Key","value":"secret-example"}],"postData":{"mimeType":"text/plain","text":"hello"}},"response":{"content":{"text":"secret-example"}}}]}}`, "HAR", "POST", "https://example.invalid", "hello"},
	} {
		batch, e := Parse(tc.src)
		if e != nil {
			t.Errorf("%s: %v", tc.format, e)
			continue
		}
		d := batch.Drafts[0]
		if d.Format != tc.format || d.Request.Method != tc.method || d.Request.URL != tc.endpoint || d.Request.Body != tc.body {
			t.Errorf("mismatch %+v want %+v", d, tc)
		}
		data, _ := json.Marshal(batch)
		if strings.Contains(string(data), "secret-example") {
			t.Errorf("leaked %s", data)
		}
	}
}
func TestReject(t *testing.T) {
	for _, src := range []string{
		`curl 'https://example.invalid' ; echo nope`,
		`curl "https://example.invalid/$(echo no)"`,
		`curl 'https://example.invalid' --data @file`,
		`curl -H @headers 'https://example.invalid'`,
		`curl 'https://example.invalid' -o anywhere`,
		`curl 'file:///temp'`,
		`curl 'https://example.invalid`,
		`fetch("https://example.invalid",runCode())`,
		`fetch("https://example.invalid");something()`,
		`{"log":{"entries":[]}}`, "GET /missing HTTP/1.1\n",
		"curl https://example.invalid \n next",
	} {
		if _, err := Parse(src); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}
func TestInertTemplate(t *testing.T) {
	out, err := Parse(`curl https://example.invalid -H 'X-Foo: {{secret.TOKEN}}' --data-raw '{{secret.X}}'`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "{{secret.") {
		t.Error("imported active template")
	}
}
func TestHARSelection(t *testing.T) {
	out, err := Parse(`{"log":{"entries":[{"request":{"url":"data:ignored"}},{"request":{"url":"https://example.invalid/1"}},{"request":{"url":"https://example.invalid/2"}}]}}`)
	if err != nil || len(out.Drafts) != 2 || out.Ignored != 1 {
		t.Fatal(out, err)
	}
}
func FuzzParse(f *testing.F) {
	for _, seed := range []string{"curl -H", "fetch(1)", "GET / HTTP/1.1\nHost: test.invalid", "{}", "curl 'https://test.invalid/'", "curl --data-raw $'a\\nb'"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) <= 65536 {
			_, _ = Parse(input)
		}
	})
}

func TestWindowsBrowserCopy(t *testing.T) {
	got, err := Parse(`curl.exe ^"https://example.invalid/path?a=1^&b=2^" ^
    -H ^"X-Demo: header value^" ^
    --data-raw ^"^{\^"demo\^":123^}^"`)
	if err != nil {
		t.Fatal(err)
	}
	r := got.Drafts[0].Request
	if r.URL != "https://example.invalid/path?a=1&b=2" || r.Body != `{"demo":123}` || r.Headers[0].Value != "header value" {
		t.Errorf("%+v", r)
	}
}
func TestNoTemplateAfterJSONDecoding(t *testing.T) {
	d, err := Parse(`curl 'https://example.invalid/' --json '{"password":"drop","keep":"\u007b\u007bsecret.API\u007d\u007d"}'`)
	if err != nil || strings.Contains(d.Drafts[0].Request.Body, "{{secret.") {
		t.Fatal(d, err)
	}
}

func TestBackupCaptureConversion(t *testing.T) {
	headers := "\nX-Backup-Timestamp: sample-time\nx-backup-nonce: sample-nonce\nX-Backup-Signature: sample-sig\n\n"
	for _, tc := range []struct{ url, expected string }{
		{"https://example.invalid/mirror/api/backup", "https://example.invalid/mirror"},
		{"http://example.invalid/api/backup", ""},
		{"https://example.invalid/api/backup?q=x", ""},
		{"https://example.invalid/other", ""},
	} {
		got, err := Parse("GET " + tc.url + " HTTP/1.1" + headers)
		if err != nil || got.Drafts[0].BackupServer != tc.expected {
			t.Error(tc, err)
			continue
		}
		b, _ := json.Marshal(got)
		if strings.Contains(string(b), "sample-") || len(got.Drafts[0].Request.Headers) != 0 {
			t.Error("kept a replay header")
		}
	}
	got, err := Parse("GET /api/backup HTTP/1.1\nHost: example.invalid\n")
	if err != nil || got.Drafts[0].BackupServer != "" {
		t.Fatal("offered on ordinary requests")
	}
}

func TestBoundedCollections(t *testing.T) {
	base := `{"request":{"url":"https://example.invalid/"}}`
	for _, data := range []string{
		`{"log":{"entries":{}}}`,
		`fetch("https://example.invalid",{"headers":[["a","b","c"]]})`,
		`fetch("https://example.invalid",{"headers":{"x":"a","x":"b"}})`,
		`fetch("https://example.invalid",{},null)`,
		`fetch("https://example.invalid",{"headers":[` + strings.Repeat(`["a","b"],`, 256) + `["x","y"]]})`,
		"GET / HTTP/1.1\nHost: test.invalid\n" + strings.Repeat("X: 1\n", 259),
		"GET / HTTP/1.1 " + strings.Repeat("x ", 10000),
		`{"request":{"url":"https://example.invalid","postData":{"params":[` + strings.Repeat("{},", 8193) + `{}]}}}`,
	} {
		if _, err := Parse(data); err == nil {
			t.Error("accepted oversized or ambiguous request")
		}
	}
	oversized := `{"request":{"url":"https://example.invalid/too-many","headers":[` + strings.Repeat("{},", 256) + `{}]}}`
	b, err := Parse(`{"log":{"entries":[` + oversized + "," + strings.Repeat(base+",", 101) + base + `]}}`)
	if err != nil || len(b.Drafts) != 100 || b.Ignored != 3 || b.Drafts[0].Request.URL != "https://example.invalid/" {
		t.Fatal("HAR limit and skip", err)
	}
	for _, data := range []string{
		`{"request":{"url":"https://example.invalid","cookies":[{"name":"a","value":"test-only"}],"postData":{"mimeType":"application/x-www-form-urlencoded","params":[{"name":"v","value":"a b"}]}}}`,
		`fetch("https://example.invalid",{"body":"v=a+b","headers":[["X-A","1"]]})`,
	} {
		b, err = Parse(data)
		if err != nil || len(b.Drafts) != 1 || b.Drafts[0].Request.Body != "v=a+b" {
			t.Fatal("bad body conversion", err)
		}
		doc, _ := json.Marshal(b)
		if strings.Contains(string(doc), "test-only") {
			t.Error("copied cookie")
		}
	}
}

func BenchmarkHARBatch(b *testing.B) {
	const entry = `{"request":{"url":"https://example.invalid/file","method":"GET"}}`
	src := `{"log":{"entries":[` + strings.Repeat(entry+",", 24999) + entry + `]}}`
	b.ReportAllocs()
	b.SetBytes(int64(len(src)))
	b.ResetTimer()
	for range b.N {
		got, err := Parse(src)
		if err != nil || len(got.Drafts) != 100 || got.Ignored != 24900 {
			b.Fatal("HAR batch", err)
		}
	}
}
