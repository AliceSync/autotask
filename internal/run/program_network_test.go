package run

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
)

func TestProgramRoute(t *testing.T) {
	roots := x509.NewCertPool()
	var dnsHits, upstreamHits, targets atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Client") != "test" || r.URL.RequestURI() != "/asset?k=1&k=2" || !strings.HasPrefix(r.Host, "app.invalid:") {
			t.Errorf("unexpected origin metadata")
			w.WriteHeader(400)
			return
		}
		targets.Add(1)
		io.WriteString(w, "fixture-only")
	}
	plain := httptest.NewServer(http.HandlerFunc(handler))
	defer plain.Close()
	secure := fixtureTLS(t, roots, "app.invalid", handler)
	dns := fixtureTLS(t, roots, "dns.invalid", func(w http.ResponseWriter, r *http.Request) {
		dnsHits.Add(1)
		b, _ := io.ReadAll(r.Body)
		name, n, e := dnsName(b, 12)
		if e != nil || name != "app.invalid" || len(b) != n+4 || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("DNS question")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(dnsReply(b, "127.0.0.1"))
	})
	const upstreamPassword = "local-only:private-test"
	gateway := httptest.NewServer(localConnect(t, []string{addrOf(dns), addrOf(plain), addrOf(secure)}, upstreamPassword, &upstreamHits))
	defer gateway.Close()
	global := plan.Network{Proxy: plan.Proxy{Mode: "custom", URL: gateway.URL, SecretRef: "{{secret.TEST}}", Credential: upstreamPassword}, DNS: plan.Resolver{Mode: "doh", URL: dns.URL + "/dns-query", Family: "ipv4"}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	r := Runner{AllowPrivate: true, AllowExec: true, Roots: roots}
	p, err := r.programRoute(ctx, global)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	env := p.env()
	if len(env) != 6 || strings.Contains(strings.Join(env, "\n"), upstreamPassword) || !strings.Contains(env[0], "@127.0.0.1:") || strings.Contains(p.mask(env[0]+" "+p.basic), p.key) {
		t.Fatal("child proxy binding")
	}
	check := func(credential, origin string, code int) {
		t.Helper()
		proxyURL, _ := url.Parse("http://" + p.address)
		if credential != "" {
			proxyURL.User = url.UserPassword("task", credential)
		}
		tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{RootCAs: roots}}
		defer tr.CloseIdleConnections()
		req, _ := http.NewRequestWithContext(ctx, "GET", origin+"/asset?k=1&k=2", nil)
		req.Header.Set("X-Client", "test")
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != code || code == 200 && string(b) != "fixture-only" {
			t.Fatal(resp.StatusCode)
		}
	}
	check("", fxHost(plain, "app.invalid"), 407)
	check("wrong", fxHost(plain, "app.invalid"), 407)
	if upstreamHits.Load() != 0 || dnsHits.Load() != 0 {
		t.Fatal("unauthorized request left the process")
	}
	check(p.key, fxHost(plain, "app.invalid"), 200)
	check(p.key, fxHost(secure, "app.invalid"), 200)
	if upstreamHits.Load() != 3 || dnsHits.Load() != 1 || targets.Load() != 2 {
		t.Fatal(upstreamHits.Load(), dnsHits.Load(), targets.Load())
	}
	// Leave a tunnel open while the parent stops. Both peers must close.
	c, err := net.DialTimeout("tcp", p.address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n", addrOf(plain), addrOf(plain), p.basic)
	reader := bufio.NewReader(c)
	reply, e := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if e != nil || reply.StatusCode != 200 {
		t.Fatal(e, reply)
	}
	cancel()
	if _, err = reader.ReadByte(); err == nil {
		t.Fatal("tunnel still readable")
	} else if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("cancel did not close tunnel")
	}
	done := make(chan struct{})
	go func() { p.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy stop hung")
	}
	if conn, e := net.DialTimeout("tcp", p.address, time.Second); e == nil {
		conn.Close()
		t.Fatal("proxy still listening")
	}
}

func TestProgramRoutePolicy(t *testing.T) {
	r := Runner{AllowExec: true}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	direct := plan.Network{Proxy: plan.Proxy{Mode: "direct"}, DNS: plan.Resolver{Mode: "system"}}
	d, err := r.programRoute(ctx, direct)
	if err != nil || d != nil || !slices.Contains(d.env(), "no_proxy=*") {
		t.Fatal("unnecessary listener")
	}
	no := plan.Network{Proxy: plan.Proxy{Mode: "custom", URL: "http://127.0.0.1:1"}}
	if _, err = r.programRoute(ctx, no); err == nil {
		t.Fatal("private upstream without permission")
	}
	r.AllowLocalProxy = true
	p, err := r.programRoute(ctx, no)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	for _, tc := range []struct {
		method, uri string
		code        int
	}{{"GET", "/relative", 400}, {"GET", "http://127.0.0.1:2/", 502}, {"CONNECT", "127.0.0.1:2", 502}, {"CONNECT", "127.0.0.1:0", 400}} {
		req := httptest.NewRequest(tc.method, tc.uri, nil)
		req.Header.Set("Proxy-Authorization", "Basic "+p.basic)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
	}
	// Local printenv is a fixed test executable. It makes no outbound requests.
	path := "/usr/bin/printenv"
	if _, err := os.Stat(path); err != nil {
		t.Skip("local printenv unavailable")
	}
	task := plan.Action{Type: "command", Network: &no, Program: &plan.Program{Path: path, Args: []string{"HTTPS_PROXY"}, LogOutput: true}}
	out, err := r.Do(ctx, task)
	if err != nil || !strings.HasPrefix(out.Output, "http://task:[masked]@127.0.0.1:") {
		t.Fatal("missing temporary proxy", err)
	}
	task.Network = &direct
	task.Program.Args = []string{"no_proxy"}
	if v, err := r.Do(ctx, task); err != nil || v.Output != "*\n" {
		t.Fatal(v.Output, err)
	}
	task.Network = nil
	task.Program.Args = []string{"HTTP_PROXY"}
	if _, err := r.Do(ctx, task); err == nil {
		t.Fatal("unexpected inherited environment")
	}
}
