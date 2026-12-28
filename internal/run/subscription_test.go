package run

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"autotask/internal/entries"
	"autotask/internal/plan"
)

func gzipDocument(t *testing.T, data []byte) []byte {
	t.Helper()
	var encoded bytes.Buffer
	z := gzip.NewWriter(&encoded)
	if _, err := z.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}
func TestFeedBounds(t *testing.T) {
	valid := gzipDocument(t, []byte("<feed/>"))
	huge := bytes.Repeat([]byte("x"), entries.MaxBytes+1)
	invalid := bytes.Clone(valid)
	invalid[len(valid)-6] ^= 1
	for _, tc := range []struct {
		data     []byte
		encoding []string
		size     int64
	}{
		{huge, nil, -1},
		{[]byte("x"), nil, entries.MaxBytes + 1},
		{gzipDocument(t, huge), []string{"gzip"}, -1},
		{valid, []string{"gzip", "identity"}, -1},
		{append(bytes.Clone(valid), valid...), []string{"gzip"}, -1},
		{valid[:len(valid)-1], []string{"gzip"}, -1},
		{invalid, []string{"GZip"}, -1},
		{nil, []string{"gzip"}, 0},
		{[]byte("x"), []string{"br"}, 1},
	} {
		res := http.Response{Body: io.NopCloser(bytes.NewReader(tc.data)), Header: http.Header{"Content-Encoding": tc.encoding}, ContentLength: tc.size}
		if _, err := readFeedBody(&res); err == nil {
			t.Errorf("accepted bad document %v %d", tc.encoding, len(tc.data))
		}
	}
	for _, bad := range []string{`*`, `W/*`, "bad", "\"bad\n\"", `"a","b"`, `"` + strings.Repeat("a", 1023) + `"`} {
		if etag(bad) != "" {
			t.Error("unsafe validator")
		}
	}
	if etag(`"strong"`) != `"strong"` || etag(`W/"weak"`) != `W/"weak"` || httpDate("invalid") != "" {
		t.Error("validator")
	}
}
func TestFeedTransport(t *testing.T) {
	raw := []byte(`<?xml version="1.0"?><?xml-stylesheet type="text/xsl" href="/no-fetch"?><rss><channel><item><title>News</title><link>news</link></item></channel></rss>`)
	compressed := gzipDocument(t, raw)
	var calls atomic.Int64
	const date = "Wed, 07 Jan 2026 03:04:05 GMT"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Error("no compression hint")
		}
		prev := r.Header.Get("If-Modified-Since")
		if prev != "" && r.URL.Path != "/sub/redirect" {
			t.Error("cross-request validator")
		}
		switch r.URL.Path {
		case "/sub/redirect":
			if prev == date {
				w.WriteHeader(304)
				return
			}
			w.Header().Set("Last-Modified", date)
			w.Header().Set("ETag", "*")
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(compressed)
		case "/start":
			http.Redirect(w, r, "/sub/redirect", 302)
		case "/list":
			if !strings.HasPrefix(r.Header.Get("Accept"), "application/json") {
				t.Error("accept")
			}
			io.WriteString(w, `[{"name":"one"}]`)
		case "/range":
			w.Header().Set("Content-Range", "bytes 0-10/100")
			w.Write(raw)
		case "/not-modified":
			w.WriteHeader(304)
		case "/bad":
			w.WriteHeader(503)
		default:
			t.Error("followed stylesheet or article")
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	worker := Runner{AllowPrivate: true}
	a := plan.Action{Type: "http", Request: &plan.Request{URL: srv.URL + "/sub/redirect", Method: "GET", TLS: "standard", Expect: "200"}, Output: &plan.Output{Type: "inbox", FirstLimit: 20}, Processor: &plan.Processor{Type: "feed"}}
	res, err := worker.Do(context.Background(), a)
	if err != nil || res.Poll == nil || res.Poll.Validators.Modified != date || res.Poll.Validators.ETag != "" || res.Size != int64(len(raw)) {
		t.Fatal("bad response", res, err)
	}
	ctx := WithValidators(context.Background(), res.Poll.Validators)
	res, err = worker.Do(ctx, a)
	if err != nil || res.Poll != nil || !res.Subscription.Unchanged {
		t.Fatal("unexpected 304 handling", res, err)
	}
	for _, path := range []string{"/start", "/range", "/not-modified", "/bad"} {
		a.Request.URL = srv.URL + path
		if v, err := worker.Do(ctx, a); err == nil || v.Poll != nil || v.Subscription != nil {
			t.Error("invalid response stored", path)
		}
	}
	a.Request.URL = srv.URL + "/start"
	a.Request.Follow = true
	res, err = worker.Do(ctx, a)
	if err != nil || res.Poll == nil || res.Poll.Validators.Modified != "" || res.Poll.Items[0].URL != srv.URL+"/sub/news" {
		t.Fatal("relative link from final URL", err)
	}
	a.Request.URL = srv.URL + "/list"
	a.Processor = &plan.Processor{Type: "json-list", Title: "/name"}
	res, err = worker.Do(ctx, a)
	if err != nil || res.Poll == nil || res.Poll.Total != 1 || calls.Load() != 9 {
		t.Fatal("list requests", calls.Load(), err)
	}
}
