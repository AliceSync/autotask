package run

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"autotask/internal/plan"
)

func TestAddresses(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "::ffff:192.168.1.10", "10.0.0.1", "fc00::10"} {
		ip := netip.MustParseAddr(s)
		if permitted(ip, false) || !permitted(ip, true) {
			t.Error(s)
		}
	}
	for _, s := range []string{"169.254.169.254", "0.0.0.0", "::", "fe80::1", "ff02::1", "198.18.0.1", "100.64.0.4", "64:ff9b::7f00:1", "192.0.2.1"} {
		ip := netip.MustParseAddr(s)
		if permitted(ip, false) || permitted(ip, true) {
			t.Error(s)
		}
	}
	// Pure address classification. No network requests to these addresses.
	if !permitted(netip.MustParseAddr("8.8.8.8"), false) {
		t.Error("public IP classified as private")
	}
}

func TestHTTP(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
		case "/external":
			http.Redirect(w, r, "http://127.0.0.1:1/other", 302)
		case "/ok":
			fmt.Fprint(w, "success")
		default:
			b, _ := io.ReadAll(r.Body)
			if string(b) != "data" || r.Method != "POST" || len(r.Header.Values("X-Test")) != 2 {
				t.Error("request mismatch")
			}
			w.WriteHeader(201)
			fmt.Fprint(w, "created")
		}
	}))
	defer local.Close()
	ctx := context.Background()
	req := plan.Request{URL: local.URL + "/?code=private", Method: "POST", Headers: []plan.Header{{Name: "X-Test", Value: "a"}, {Name: "X-Test", Value: "b"}}, Body: "data", Contains: "created", Preview: true, Expect: "200-204"}
	r := Runner{}
	if _, err := r.request(ctx, plan.Action{Type: "http", Request: &req}); !errors.Is(err, errNetwork) || strings.Contains(err.Error(), "private&") || strings.Contains(err.Error(), "code=") {
		t.Fatalf("policy failure: %v", err)
	}
	r.AllowPrivate = true
	out, err := r.request(ctx, plan.Action{Type: "http", Request: &req})
	if err != nil || out.HTTPStatus != 201 || out.Output != "created" {
		t.Error(out, err)
	}
	req.Contains = "absent"
	if _, err := r.request(ctx, plan.Action{Type: "http", Request: &req}); err == nil {
		t.Error("missed assertion")
	}
	req = plan.Request{URL: local.URL + "/redirect", Method: "GET", Expect: "200", Contains: "success"}
	if _, err := r.request(ctx, plan.Action{Type: "http", Request: &req}); err == nil {
		t.Error("followed by default")
	}
	req.Follow = true
	if _, err := r.request(ctx, plan.Action{Type: "http", Request: &req}); err != nil {
		t.Error(err)
	}
	req.URL = local.URL + "/external"
	if _, err := r.request(ctx, plan.Action{Type: "http", Request: &req}); !errors.Is(err, errRedirect) {
		t.Error(err)
	}
}
func TestTLS(t *testing.T) {
	profiles := []string{"standard"}
	if HasUTLS {
		profiles = append(profiles, "chrome", "firefox", "safari")
	}
	for _, h2 := range []bool{false, true} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "local TLS %s", r.Proto)
		}))
		srv.EnableHTTP2 = h2
		srv.StartTLS()
		defer srv.Close()
		roots := x509.NewCertPool()
		roots.AddCert(srv.Certificate())
		for _, p := range profiles {
			t.Run(fmt.Sprintf("%s-h2-%t", p, h2), func(t *testing.T) {
				r := Runner{AllowPrivate: true, Roots: roots}
				req := plan.Request{URL: srv.URL, Method: "GET", TLS: p, Expect: "200", Preview: true}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				v, err := r.request(ctx, plan.Action{Type: "http", Request: &req})
				want := "HTTP/1.1"
				if h2 {
					want = "HTTP/2.0"
				}
				if err != nil || v.Output != "local TLS "+want {
					t.Fatalf("%+v %v", v, err)
				}
				r.Roots = x509.NewCertPool()
				if _, err := r.request(ctx, plan.Action{Type: "http", Request: &req}); err == nil {
					t.Fatal("untrusted certificate accepted")
				}
			})
		}
	}
}
func TestDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			w.(http.Flusher).Flush()
			fmt.Fprint(w, strings.Repeat("s", 2<<20))
			return
		}
		fmt.Fprint(w, "safe local data")
	}))
	defer srv.Close()
	r := Runner{AllowPrivate: true, Downloads: t.TempDir()}
	ctx := context.Background()
	req := plan.Transfer{Request: plan.Request{Method: "GET", URL: srv.URL, Expect: "200"}, Output: plan.Output{Type: "file", SaveAs: "report.txt", MaxMB: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("safe local data")))}}
	out, err := doFile(ctx, r, req)
	if err != nil || out.SHA256 != req.SHA256 {
		t.Fatal(err, out)
	}
	dest := filepath.Join(r.Downloads, req.SaveAs)
	if st, err := os.Stat(dest); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("%v %v", st, err)
	}
	if _, err := doFile(ctx, r, req); err == nil {
		t.Fatal("overwrote destination")
	}
	req.Replace = true
	req.SHA256 = strings.Repeat("0", 64)
	if _, err := doFile(ctx, r, req); err == nil {
		t.Fatal("bad checksum accepted")
	}
	req.URL += "/big"
	req.SHA256 = ""
	if _, err := doFile(ctx, r, req); err == nil {
		t.Fatal("accepted oversized stream")
	}
	b, _ := os.ReadFile(dest)
	if string(b) != "safe local data" {
		t.Error("destroyed original data")
	}
	files, _ := os.ReadDir(r.Downloads)
	if len(files) != 1 {
		t.Fatal("part file leaked")
	}
}
func TestLocal(t *testing.T) {
	r := Runner{}
	a := plan.Action{Type: "command", Program: &plan.Program{Path: "/bin/echo", Args: []string{"literal; echo 42"}, LogOutput: true}}
	if _, err := r.Do(context.Background(), a); err == nil {
		t.Fatal("default enabled")
	}
	r.AllowExec = true
	result, err := r.Do(context.Background(), a)
	if err != nil || result.Output != "literal; echo 42\n" {
		t.Error(result, err)
	}
	a = plan.Action{Type: "script", Program: &plan.Program{Path: "/bin/sh", Args: []string{"A B"}, Script: "printf '%s' \"$1\"; exit 4", LogOutput: true}}
	result, err = r.Do(context.Background(), a)
	if err == nil || result.Output != "A B" || result.ExitCode == nil || *result.ExitCode != 4 {
		t.Error(result, err)
	}
	a.Program.Script = "sleep 10"
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	now := time.Now()
	_, err = r.Do(ctx, a)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(now) > time.Second {
		t.Error("failed to cancel group", err)
	}
}
