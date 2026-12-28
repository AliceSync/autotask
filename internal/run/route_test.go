package run

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"autotask/internal/plan"
)

func fixtureTLS(t *testing.T, roots *x509.CertPool, domain string, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(7), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{domain}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	cert, _ := x509.ParseCertificate(der)
	roots.AddCert(cert)
	s := httptest.NewUnstartedServer(h)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}
func fxHost(server *httptest.Server, domain string) string {
	return strings.Replace(server.URL, "127.0.0.1", domain, 1)
}
func addrOf(server *httptest.Server) string { u, _ := url.Parse(server.URL); return u.Host }

func relay(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() { defer close(done); io.Copy(a, b); a.Close(); b.Close() }()
	io.Copy(b, a)
	a.Close()
	b.Close()
	<-done
}

// A local test gateway accepts exactly the addresses of our test servers.
func localConnect(t *testing.T, targets []string, creds string, count *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || !slices.Contains(targets, r.Host) || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected CONNECT")
			w.WriteHeader(403)
			return
		}
		if creds != "" && r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)) {
			w.WriteHeader(407)
			return
		}
		b, err := net.DialTimeout("tcp", r.Host, time.Second)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		a, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			b.Close()
			t.Error(err)
			return
		}
		count.Add(1)
		io.WriteString(a, "HTTP/1.1 200 Connection established\r\n\r\n")
		relay(a, b)
	}
}
func localSocks(t *testing.T, targets []string, creds string, count *atomic.Int32) string {
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.SetDeadline(time.Now().Add(6 * time.Second))
				buf := make([]byte, 512)
				if _, e := io.ReadFull(c, buf[:3]); e != nil || buf[0] != 5 || buf[1] != 1 {
					return
				}
				method := byte(0)
				if creds != "" {
					method = 2
				}
				if buf[2] != method {
					c.Write([]byte{5, 255})
					return
				}
				c.Write([]byte{5, method})
				if method == 2 {
					if _, e := io.ReadFull(c, buf[:2]); e != nil || buf[0] != 1 {
						return
					}
					n := int(buf[1])
					if _, e := io.ReadFull(c, buf[:n+1]); e != nil {
						return
					}
					user := string(buf[:n])
					m := int(buf[n])
					if _, e := io.ReadFull(c, buf[:m]); e != nil {
						return
					}
					if creds != user+":"+string(buf[:m]) {
						c.Write([]byte{1, 1})
						return
					}
					c.Write([]byte{1, 0})
				}
				if _, e := io.ReadFull(c, buf[:10]); e != nil || !bytes.Equal(buf[:4], []byte{5, 1, 0, 1}) {
					return
				}
				addr := netip.AddrPortFrom(netip.AddrFrom4([4]byte(buf[4:8])), binary.BigEndian.Uint16(buf[8:10])).String()
				if !slices.Contains(targets, addr) {
					t.Error("unexpected SOCKS destination")
					return
				}
				b, e := net.DialTimeout("tcp", addr, time.Second)
				if e != nil {
					return
				}
				count.Add(1)
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				relay(c, b)
			}(conn)
		}
	}()
	return "socks5://" + ln.Addr().String()
}

func TestRoutedDoH(t *testing.T) {
	roots := x509.NewCertPool()
	var business, queries, gate atomic.Int32
	var bad atomic.Bool
	srv := fixtureTLS(t, roots, "origin.invalid", func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "origin.invalid" || r.Header.Get("Authorization") != "Bearer origin-test" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("origin credentials or TLS")
		}
		business.Add(1)
		io.WriteString(w, "verified")
	})
	dns := fixtureTLS(t, roots, "resolve.invalid", func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/dns-query" || r.Header.Get("Content-Type") != "application/dns-message" || r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" || r.TLS.ServerName != "resolve.invalid" {
			t.Error("unexpected DNS request")
		}
		name, n, e := dnsName(b, 12)
		if name != "origin.invalid" || e != nil || n+4 != len(b) {
			t.Error("DNS question")
			return
		}
		if bad.Load() {
			w.WriteHeader(500)
			return
		}
		ip := "127.0.0.1"
		if wire.Uint16(b[n:]) == dnsAAAA {
			ip = ""
		}
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(dnsReply(b, ip))
	})
	targets := []string{addrOf(srv), addrOf(dns)}
	const credential = "proxy:user-test"
	handler := localConnect(t, targets, credential, &gate)
	proxy := httptest.NewServer(handler)
	defer proxy.Close()
	httpsProxy := fixtureTLS(t, roots, "proxy.invalid", handler)
	socks := localSocks(t, targets, credential, &gate)
	r := Runner{AllowPrivate: true, Roots: roots}
	n := plan.Network{DNS: plan.Resolver{Mode: "doh", URL: fxHost(dns, "resolve.invalid") + "/dns-query", Bootstrap: "127.0.0.1"}}
	a := plan.Action{Type: "http", Request: &plan.Request{Method: "GET", URL: fxHost(srv, "origin.invalid") + "/file", Expect: "200", Contains: "verified"}, Auth: &plan.Auth{Type: "bearer", SecretRef: "{{secret.ORIGIN}}", Value: "origin-test"}, Network: &n}
	send := func() error {
		ctx, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		_, e := r.Do(ctx, a)
		return e
	}
	for _, proxyURL := range []string{"", proxy.URL, fxHost(httpsProxy, "proxy.invalid"), socks} {
		n.Proxy = plan.Proxy{Mode: "direct"}
		if proxyURL != "" {
			n.Proxy = plan.Proxy{Mode: "custom", URL: proxyURL, Bootstrap: "127.0.0.1", SecretRef: "{{secret.PROXY}}", Credential: credential}
		}
		for _, profile := range []string{"standard", "chrome"} {
			if profile != "standard" && !HasUTLS {
				continue
			}
			a.Request.TLS = profile
			business.Store(0)
			gate.Store(0)
			queries.Store(0)
			if e := send(); e != nil {
				t.Fatal(proxyURL, profile, e)
			}
			if business.Load() != 1 || queries.Load() != 2 || proxyURL != "" && gate.Load() < 2 || proxyURL == "" && gate.Load() != 0 {
				t.Fatal("route mismatch", business.Load(), queries.Load(), gate.Load())
			}
		}
		business.Store(0)
		bad.Store(true)
		if e := send(); !errors.Is(e, errDoH) || business.Load() != 0 {
			t.Fatal("DoH failure bypass", e)
		}
		bad.Store(false)
		if proxyURL != "" {
			n.Proxy.Credential = "proxy:wrong-test"
			if e := send(); !errors.Is(e, errProxyAuth) || business.Load() != 0 {
				t.Fatal("proxy failure bypass", e)
			}
		}
	}
	n.Proxy = plan.Proxy{Mode: "direct"}
	n.DNS.URL = fxHost(dns, "wrong.invalid") + "/dns-query"
	if e := send(); !errors.Is(e, errDoH) {
		t.Fatal("resolver certificate", e)
	}
	n.DNS.URL = fxHost(dns, "resolve.invalid") + "/dns-query"
	r.AllowPrivate = false
	if e := send(); !errors.Is(e, errNetwork) {
		t.Fatal("private resolver", e)
	}
	n.DNS = plan.Resolver{Mode: "system"}
	n.Proxy = plan.Proxy{Mode: "custom", URL: proxy.URL}
	if CheckNetwork(n, r.Capabilities()) == nil {
		t.Fatal("loopback proxy without permission")
	}
	r.AllowLocalProxy = true
	if e := CheckNetwork(n, r.Capabilities()); e != nil {
		t.Fatal(e)
	}
	a.Request.URL = srv.URL
	if e := send(); !errors.Is(e, errNetwork) {
		t.Fatal("local proxy cannot grant private destination", e)
	}
	if _, e := r.checked([]netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("1.2.3.4")}, false); e == nil {
		t.Fatal("mixed result escaped")
	}
}

func TestLocalGrantsOnResolution(t *testing.T) {
	// Use synthetic cached answers and literal addresses only.
	ctx := t.Context()
	allowed := true
	var classes []bool
	r := Runner{AllowPrivate: true, AllowLocalProxy: true, AuthorizeLocal: func(loopbackProxy bool) bool {
		classes = append(classes, loopbackProxy)
		return allowed
	}}
	r.route.DNS.Mode = "doh"
	r.resolver = &lookupCache{ctx: ctx, values: map[string]lookupValue{
		"intranet.invalid": {[]netip.Addr{netip.MustParseAddr("10.1.2.3")}, time.Now().Add(time.Minute)},
	}}
	local := func(host, bootstrap string, proxy bool, expectProxy bool) {
		t.Helper()
		classes = nil
		ips, err := r.resolve(ctx, host, bootstrap, proxy, proxy)
		if len(classes) != 1 || classes[0] != expectProxy {
			t.Fatalf("address %s bootstrap %s grant classes %v", host, bootstrap, classes)
		}
		if allowed && (err != nil || len(ips) != 1) || !allowed && (!errors.Is(err, errNetwork) || len(ips) != 0) {
			t.Fatalf("address %s allowed %v got %v %v", host, allowed, ips, err)
		}
	}
	for _, grant := range []bool{true, false} {
		allowed = grant
		local("intranet.invalid", "", false, false)
		local("::1", "", false, false)
		local("127.0.0.1", "", true, true)
		local("proxy.invalid", "::ffff:127.0.0.1", true, true)
		local("proxy.invalid", "192.168.0.1", true, false)
		local("fd00::1", "", true, false)
	}
	classes = nil
	if _, err := r.checked([]netip.Addr{netip.MustParseAddr("1.2.3.4")}, false); err != nil || len(classes) > 0 {
		t.Fatal("unrelated public address used a local grant", err)
	}
	if _, err := r.checked([]netip.Addr{netip.MustParseAddr("1.2.3.4"), netip.MustParseAddr("127.0.0.1")}, false); !errors.Is(err, errNetwork) {
		t.Fatal("checking only first address")
	}
}
