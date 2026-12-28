package main

import (
	"autotask/internal/core"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAccessKey(t *testing.T) {
	first, err := accessKey("")
	second, _ := accessKey("")
	if err != nil || first == second || len(first) < 32 {
		t.Fatal("per-process keys")
	}
	path := filepath.Join(t.TempDir(), "token")
	if err = os.WriteFile(path, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = accessKey(path); err == nil {
		t.Fatal("short key accepted")
	}
	if err = os.WriteFile(path, []byte(strings.Repeat("demo", 12)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if key, err := accessKey(path); err != nil || len(key) != 48 {
		t.Fatal(err)
	}
	if err = os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err = accessKey(path + ".link"); err == nil {
		t.Fatal("symlink")
	}
	if err = os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	if _, err = accessKey(path); err == nil {
		t.Fatal("group-readable token")
	}
}

func TestFlags(t *testing.T) {
	for _, args := range [][]string{{"-workers", "0"}, {"-workers", "17"}, {"-downloads", "-1"}, {"-downloads", "17"}, {"-connections", "0"}, {"-connections", "33"}, {"-listen", "0.0.0.0:8080"}, {"-listen", "[::]:8000"}, {"-listen", "localhost:7810"}, {"-data", ""}, {"extra"}, {"-unknown"}} {
		if err := start(context.Background(), args, io.Discard); err == nil {
			t.Errorf("unexpected acceptance: %v", args)
		}
	}
	var out bytes.Buffer
	if err := start(context.Background(), []string{"-version"}, &out); err != nil || !strings.Contains(out.String(), version) {
		t.Fatal("version")
	}
}

type lineSink chan string

func (s lineSink) Write(p []byte) (int, error) { s <- string(p); return len(p), nil }

func TestListenerLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "instance")
	logs := make(lineSink, 10)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- start(ctx, []string{"-data", dir, "-listen", "127.0.0.1:0"}, logs) }()
	var link string
	for link == "" {
		select {
		case <-ctx.Done():
			t.Fatal("listener timeout")
		case err := <-result:
			t.Fatal(err)
		case line := <-logs:
			for _, text := range strings.Fields(line) {
				if strings.HasPrefix(text, "http://127.0.0.1:") {
					link = text
				}
			}
		}
	}
	address, token, ok := strings.Cut(link, "#login=")
	if !ok || len(token) < 32 {
		t.Fatal("incorrect local launch link")
	}
	c := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 3 * time.Second}
	defer c.CloseIdleConnections()
	call := func(method, path, payload string, status int) []byte {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, address+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		resp, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatal("unexpected response", resp.StatusCode, err)
		}
		return data
	}
	if body := call("GET", "", "", 200); !bytes.Contains(body, []byte("AutoTask")) || bytes.Contains(body, []byte(token)) {
		t.Fatal("embedded assets")
	}
	call("POST", "api/tasks", `{"name":"local demo","trigger":{"type":"manual"},"action":{"type":"event","event":{"name":"demo"}}}`, 201)
	if body := call("GET", "api/state", "", 200); !bytes.Contains(body, []byte("local demo")) {
		t.Fatal("missing task")
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	e, err := core.Open(dir, core.Options{Limits: core.Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if len(e.Snapshot().Tasks) != 1 {
		t.Fatal("lost task on shutdown")
	}
}
