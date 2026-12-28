package run

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
)

func partsFixture(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*13 + i/227 + i>>18) % 251)
	}
	return b
}
func partRequest(url string) plan.Transfer {
	return plan.Transfer{Request: plan.Request{Method: "GET", URL: url, Expect: "200"}, Output: plan.Output{Type: "file", SaveAs: "report.bin", MaxMB: 8, Connections: 4, ChunkMB: 1, PartRetries: 1}}
}
func doFile(ctx context.Context, r Runner, d plan.Transfer) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return r.Do(ctx, plan.Action{Type: "http", Request: &d.Request, Output: &d.Output})
}
func checkSaved(t *testing.T, r Runner, want []byte) {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(r.Downloads, "report.bin"))
	if e != nil || !bytes.Equal(b, want) {
		t.Fatalf("saved file mismatch (%d bytes) %v", len(b), e)
	}
	files, _ := os.ReadDir(r.Downloads)
	if len(files) != 1 {
		t.Fatal("left temporary file", files)
	}
}
func TestSplitTransfer(t *testing.T) {
	data := partsFixture(4<<20 + 341)
	const tag = `"revision-17"`
	for _, tlsMode := range []string{"plain", "standard", "chrome"} {
		if tlsMode == "chrome" && !HasUTLS {
			continue
		}
		t.Run(tlsMode, func(t *testing.T) {
			var active, peak, first, others atomic.Int32
			both := make(chan struct{})
			var once sync.Once
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Sample") != "present" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("missing user headers")
				}
				if r.URL.Path == "/start" {
					http.Redirect(w, r, "/asset", 302)
					return
				}
				rg := r.Header.Get("Range")
				if rg != "bytes=0-0" {
					if r.Header.Get("If-Range") != tag {
						t.Error("missing validator")
					}
					if rg == "bytes=0-1048575" {
						if first.Add(1) == 1 {
							w.Header().Set("ETag", tag)
							w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-1048575/%d", len(data)))
							w.Header().Set("Content-Length", "1048576")
							w.WriteHeader(206)
							w.Write(data[:1000])
							return
						}
					} else {
						others.Add(1)
					}
					n := active.Add(1)
					defer active.Add(-1)
					for v := peak.Load(); v < n; v = peak.Load() {
						if peak.CompareAndSwap(v, n) {
							break
						}
					}
					if n >= 2 {
						once.Do(func() { close(both) })
					}
					select {
					case <-both:
					case <-time.After(3 * time.Second):
						t.Error("parts were not parallel")
					}
				}
				w.Header().Set("ETag", tag)
				http.ServeContent(w, r, "asset", time.Time{}, bytes.NewReader(data))
			}))
			pool := NewDownloadPool(2)
			runner := Runner{AllowPrivate: true, Pool: pool, Downloads: t.TempDir()}
			if tlsMode != "plain" {
				server.EnableHTTP2 = true
				server.StartTLS()
				runner.Roots = x509.NewCertPool()
				runner.Roots.AddCert(server.Certificate())
			} else {
				server.Start()
			}
			defer server.Close()
			req := partRequest(server.URL + "/start")
			req.Follow = true
			req.Headers = []plan.Header{{Name: "X-Sample", Value: "present"}}
			if tlsMode != "plain" {
				req.TLS = tlsMode
			}
			got, err := doFile(context.Background(), runner, req)
			if err != nil {
				t.Fatal(err)
			}
			p := got.Transfer
			if got.HTTPStatus != 206 || p == nil || p.Mode != "parts" || p.Parts != 5 || p.Requests != 8 || p.Completed != 5 || p.Peak != 2 || p.Active != 0 || p.Retries != 1 || p.Received != int64(len(data)) || p.Total != p.Received || peak.Load() != 2 || pool.Used() != 0 || first.Load() != 2 || others.Load() != 4 {
				t.Fatalf("progress=%+v peak=%d used=%d first=%d others=%d", p, peak.Load(), pool.Used(), first.Load(), others.Load())
			}
			if got.Size != int64(len(data)) || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal("digest")
			}
			checkSaved(t, runner, data)
		})
	}
}

func TestSplitFallbackAndPinnedHash(t *testing.T) {
	data := partsFixture(2<<20 + 67)
	for _, mode := range []string{"ignored", "no-etag", "weak", "reject", "small", "pinned", "empty"} {
		t.Run(mode, func(t *testing.T) {
			var total atomic.Int32
			b := data
			if mode == "small" {
				b = data[:9]
			}
			if mode == "empty" {
				b = nil
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				total.Add(1)
				if mode == "ignored" {
					w.Write(b)
					return
				}
				if mode == "reject" && r.Header.Get("Range") != "" {
					w.WriteHeader(416)
					return
				}
				if mode == "weak" {
					w.Header().Set("ETag", `W/"unstable"`)
				}
				if mode == "small" {
					w.Header().Set("ETag", `"tiny"`)
				}
				http.ServeContent(w, r, "asset", time.Time{}, bytes.NewReader(b))
			}))
			defer server.Close()
			d := partRequest(server.URL)
			pool := NewDownloadPool(1)
			if mode == "pinned" {
				d.SHA256 = fmt.Sprintf("%x", sha256.Sum256(b))
			}
			r := Runner{Downloads: t.TempDir(), AllowPrivate: true, Pool: pool}
			v, err := doFile(context.Background(), r, d)
			if err != nil {
				t.Fatal(err)
			}
			p := v.Transfer
			if mode == "pinned" {
				if p.Mode != "parts" || p.Parts != 3 || total.Load() != 4 {
					t.Fatal(p, total.Load())
				}
			} else if p.Mode != "single" || p.Fallback == "" || total.Load() > 2 || mode == "ignored" && total.Load() != 1 {
				t.Fatal(p, total.Load())
			}
			if v.Size != int64(len(b)) || pool.Used() != 0 {
				t.Fatal(v)
			}
			checkSaved(t, r, b)
		})
	}
}
func TestSplitRejectsCorruption(t *testing.T) {
	data := partsFixture(1<<20 + 7)
	for _, mode := range []string{"changed", "oversized", "range", "bad-probe", "ignore-after-probe", "short", "extra", "encoding", "digest", "missing-tag", "change-total", "rate-limit"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"stable"`)
				if r.Header.Get("Range") == "bytes=0-0" {
					if mode == "bad-probe" {
						w.Header().Set("Content-Range", "bytes 0-1/100")
						w.WriteHeader(206)
						return
					}
					http.ServeContent(w, r, "test.bin", time.Time{}, bytes.NewReader(data))
					return
				}
				var a, b int
				if _, e := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b); e != nil {
					t.Error("missing range")
					return
				}
				size := len(data)
				switch mode {
				case "changed":
					w.Header().Set("ETag", `"different"`)
				case "missing-tag":
					w.Header().Del("ETag")
				case "ignore-after-probe":
					w.WriteHeader(200)
					return
				case "range":
					a++
				case "change-total":
					size++
				case "encoding":
					w.Header().Set("Content-Encoding", "gzip")
				case "rate-limit":
					w.WriteHeader(429)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, size))
				w.WriteHeader(206)
				w.(http.Flusher).Flush()
				if mode == "short" {
					b--
				}
				w.Write(data[a : b+1])
				if mode == "extra" {
					io.WriteString(w, "X")
				}
			}))
			defer server.Close()
			d := partRequest(server.URL)
			d.Replace = true
			d.PartRetries = 0
			if mode == "oversized" {
				d.MaxMB = 1
			}
			if mode == "digest" {
				d.SHA256 = strings.Repeat("0", 64)
			}
			r := Runner{Downloads: t.TempDir(), Pool: NewDownloadPool(2), AllowPrivate: true}
			old := []byte("existing")
			if e := os.WriteFile(filepath.Join(r.Downloads, d.SaveAs), old, 0600); e != nil {
				t.Fatal(e)
			}
			_, err := doFile(context.Background(), r, d)
			if err == nil || r.Pool.Used() != 0 {
				t.Fatal("unsafe file committed or permits leaked")
			}
			checkSaved(t, r, old)
		})
	}
}

func TestSplitCancelAndPoolResize(t *testing.T) {
	data := partsFixture(3<<20 + 9)
	started := make(chan struct{}, 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		if r.Header.Get("Range") == "bytes=0-0" {
			http.ServeContent(w, r, "asset", time.Time{}, bytes.NewReader(data))
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	pool := NewDownloadPool(1)
	r := Runner{Downloads: t.TempDir(), Pool: pool, AllowPrivate: true}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	progress := &Progress{}
	go func() { _, err := doFile(WithProgress(ctx, progress), r, partRequest(server.URL)); done <- err }()
	wait := func() {
		t.Helper()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("requests blocked")
		}
	}
	wait()
	if pool.Used() != 1 {
		t.Fatal("incorrect limit")
	}
	pool.Resize(2)
	wait()
	if pool.Used() != 2 || progress.Snapshot().Active != 2 {
		t.Fatal("missing active connections")
	}
	pool.Resize(1)
	if pool.Used() != 2 {
		t.Fatal("shrink interrupted active requests")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled transfer succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel didn't release waiters")
	}
	files, _ := os.ReadDir(r.Downloads)
	if len(files) != 0 || pool.Used() != 0 || len(pool.queue) != 0 || progress.Snapshot().Active != 0 {
		t.Fatal("leaked resources")
	}
}

func TestAttemptRequestRate(t *testing.T) {
	p := &Progress{}
	p.connections(1)
	p.connections(1)
	p.connections(-1)
	if live := p.Snapshot(); live == nil || live.Mode != "request" || live.Requests != 2 || live.Active != 1 || live.Peak != 2 {
		t.Fatalf("live snapshot: %+v", live)
	}
	p.start("parts", 4<<20, 4, "")
	p.connections(-1)
	p.first = p.last.Add(-2 * time.Second)
	before := p.Snapshot()
	if before.RequestsPerSecond != 1 || before.Active != 0 || before.Mode != "parts" {
		t.Fatalf("final rate: %+v", before)
	}
	p.first = p.last.Add(-990 * time.Millisecond)
	if p.Snapshot().RequestsPerSecond != 0 {
		t.Fatal("sub-second sample should not report a rate")
	}
	p.Reset()
	if p.Snapshot() != nil || !p.first.IsZero() || !p.last.IsZero() || before.Requests != 2 {
		t.Fatal("attempt reset leaked progress or changed a previous snapshot")
	}
	p.start("probe", 0, 0, "")
	p.connections(1)
	p.first = time.Now().Add(-time.Second)
	if current := p.Snapshot(); current.Requests != 1 || current.RequestsPerSecond <= 0 || current.RequestsPerSecond > 1 {
		t.Fatalf("running rate: %+v", current)
	}
	p.connections(-1)
}
