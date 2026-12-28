package run

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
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

// Generate only synthetic ciphertext using the server's wire layout. There
// is no production key, real vault or decryption operation in this test.
func syntheticBackup(t *testing.T, key string) []byte {
	t.Helper()
	secret := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	return aead.Seal(nil, nil, []byte(`{"dummy":"local fixture for transport tests"}`), nil)
}

type testSource struct {
	Server, SecretRef, SigningKey, RunID, TaskID string
	Keep, MaxMB                                  int
}

func (b testSource) action() plan.Action {
	preset := plan.Signing{Algorithm: "sha256", Encoding: "hex", KeyEncoding: "text", Message: "{{timestamp}}.{{nonce}}", TimestampFormat: "unix", NonceFormat: "hex", SignatureHeader: "X-Backup-Signature", TimestampHeader: "X-Backup-Timestamp", NonceHeader: "X-Backup-Nonce", ClockPath: "time", ClockPointer: "/timestamp", ClockUnit: "s"}
	return plan.Action{Type: "http", Request: &plan.Request{Method: "GET", TLS: "standard", Expect: "200", URL: b.Server + "/api/backup", TaskID: b.TaskID, RunID: b.RunID}, Auth: &plan.Auth{Type: "hmac", Signing: &preset, SecretRef: b.SecretRef, Value: b.SigningKey}, Output: &plan.Output{Type: "archive", SaveAs: "backup.bwenc", MinBytes: 29, MediaType: "application/octet-stream", MaxMB: b.MaxMB, Keep: b.Keep}}
}
func testArchive(t *testing.T, srv *httptest.Server) (Runner, testSource) {
	t.Helper()
	ca := x509.NewCertPool()
	ca.AddCert(srv.Certificate())
	r := Runner{AllowPrivate: true, Roots: ca, Archives: filepath.Join(t.TempDir(), "archives"), Pool: NewDownloadPool(1)}
	b := testSource{TaskID: rand.Text(), RunID: rand.Text(), Server: srv.URL, SecretRef: "{{secret.TEST}}", SigningKey: rand.Text(), MaxMB: 1}
	return r, b
}
func backupOnce(r Runner, b testSource) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return r.Do(ctx, b.action())
}

func TestBitwardenGoContract(t *testing.T) {
	key := rand.Text()
	ciphertext := syntheticBackup(t, key)
	var clock, backups atomic.Int32
	var seen sync.Map
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Range") != "" || r.Header.Get("Authorization") != "" || strings.Contains(fmt.Sprint(r.Header), key) {
			t.Error("unsafe handshake")
		}
		switch r.URL.Path {
		case "/prefix/api/time":
			if r.Header.Get("X-Backup-Signature") != "" {
				t.Error("signature sent to time endpoint")
			}
			clock.Add(1)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"timestamp":1822688888,"iso":"test-only"}`)
		case "/prefix/api/backup":
			stamp := r.Header.Get("X-Backup-Timestamp")
			nonce := r.Header.Get("X-Backup-Nonce")
			raw, err := hex.DecodeString(nonce)
			if err != nil || len(raw) != 16 || stamp != "1822688888" {
				t.Error("invalid clock or nonce")
			}
			if _, again := seen.LoadOrStore(nonce, true); again {
				t.Error("request nonce was reused")
			}
			mac := hmac.New(sha256.New, []byte(key))
			mac.Write([]byte(stamp))
			mac.Write([]byte{'.'})
			mac.Write([]byte(nonce))
			got, _ := hex.DecodeString(r.Header.Get("X-Backup-Signature"))
			if !hmac.Equal(got, mac.Sum(nil)) {
				t.Error("signature mismatch")
				w.WriteHeader(401)
				return
			}
			backups.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(ciphertext)
		default:
			t.Error("unexpected route")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	r, b := testArchive(t, srv)
	b.SigningKey = key
	b.Server += "/prefix"
	b.Keep = 2
	var paths []string
	for range 4 {
		b.RunID = rand.Text()
		v, e := backupOnce(r, b)
		if e != nil {
			t.Fatal(e)
		}
		if v.HTTPStatus != 200 || v.Output != "" || v.Size != int64(len(ciphertext)) || v.SHA256 != fmt.Sprintf("%x", sha256.Sum256(ciphertext)) ||
			v.Transfer.Mode != "archive" || v.Transfer.Active != 0 || v.Transfer.Peak != 1 || r.Pool.Used() != 0 {
			t.Fatal("backup result", v)
		}
		path := filepath.Join(filepath.Dir(r.Archives), v.File)
		dir := filepath.Dir(path)
		paths = append(paths, path)
		raw, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(raw, ciphertext) {
			t.Fatal("ciphertext changed")
		}
		for _, p := range []string{r.Archives, filepath.Join(r.Archives, b.TaskID), dir, path, filepath.Join(dir, sumsName), filepath.Join(dir, receiptName)} {
			info, e := os.Lstat(p)
			if e != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatal("not private", p)
			}
		}
		meta, e := os.ReadFile(filepath.Join(dir, receiptName))
		var receipt receipt
		if e != nil || json.Unmarshal(meta, &receipt) != nil || receipt.SHA256 != v.SHA256 || receipt.Run != b.RunID ||
			bytes.Contains(meta, []byte(key)) || bytes.Contains(meta, []byte(b.Server)) {
			t.Fatal("receipt mismatch")
		}
		text, e := os.ReadFile(filepath.Join(dir, sumsName))
		if e != nil || string(text) != v.SHA256+"  backup.bwenc\n" {
			t.Fatal("checksum mismatch")
		}
	}
	if clock.Load() != 4 || backups.Load() != 4 {
		t.Fatal("incorrect number of requests")
	}
	for i, p := range paths {
		_, e := os.Stat(p)
		if (i < 2) != os.IsNotExist(e) {
			t.Fatal("rotation mismatch", i)
		}
	}
}
func TestBackupFailClosed(t *testing.T) {
	for _, mode := range []string{"time-invalid", "time-huge", "time-error", "time-redirect", "redirect", "auth", "html", "encoding", "short", "partial", "large", "truncated", "untrusted", "private", "link"} {
		t.Run(mode, func(t *testing.T) {
			var backups atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/time":
					switch mode {
					case "time-invalid":
						io.WriteString(w, `{"timestamp":0}`)
					case "time-huge":
						io.WriteString(w, `{"timestamp":123}`+strings.Repeat(" ", 65540))
					case "time-error":
						w.WriteHeader(503)
					case "time-redirect":
						http.Redirect(w, r, "/no", 302)
					default:
						io.WriteString(w, `{"timestamp":123456}`)
					}
				case "/api/backup":
					backups.Add(1)
					w.Header().Set("Content-Type", "application/octet-stream")
					switch mode {
					case "auth":
						w.WriteHeader(401)
					case "redirect":
						http.Redirect(w, r, "/no", 307)
					case "html":
						w.Header().Set("Content-Type", "text/html")
					case "encoding":
						w.Header().Set("Content-Encoding", "gzip")
					case "short":
						w.Write([]byte("small"))
						return
					case "partial":
						w.Header().Set("Content-Range", "bytes 0-63/128")
					case "large":
						w.(http.Flusher).Flush()
						w.Write(make([]byte, (1<<20)+1))
						return
					case "truncated":
						w.Header().Set("Content-Length", "128")
					}
					w.Write(make([]byte, 64))
				default:
					t.Error("followed redirect")
				}
			}))
			defer srv.Close()
			r, b := testArchive(t, srv)
			if mode == "private" {
				r.AllowPrivate = false
			}
			if mode == "untrusted" {
				r.Roots = x509.NewCertPool()
			}
			if mode == "link" {
				if e := os.Symlink(t.TempDir(), r.Archives); e != nil {
					t.Fatal(e)
				}
			}
			out, err := backupOnce(r, b)
			if err == nil || strings.Contains(err.Error(), b.SigningKey) || out.File != "" || r.Pool.Used() != 0 {
				t.Fatal("backup not rejected", mode)
			}
			if (strings.HasPrefix(mode, "time-") || mode == "private" || mode == "untrusted" || mode == "link") && backups.Load() != 0 {
				t.Fatal("unexpected backup request")
			}
			entries, _ := os.ReadDir(filepath.Join(r.Archives, b.TaskID))
			if len(entries) != 0 {
				t.Fatal("retained incomplete data")
			}
		})
	}
}
func TestRotationScope(t *testing.T) {
	var disabled atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/time" {
			io.WriteString(w, `{"timestamp":555}`)
			return
		}
		if disabled.Load() {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(make([]byte, 80))
	}))
	defer srv.Close()
	r, b := testArchive(t, srv)
	var archives []string
	save := func() {
		t.Helper()
		b.RunID = rand.Text()
		v, e := backupOnce(r, b)
		if e != nil {
			t.Fatal(e)
		}
		archives = append(archives, filepath.Join(filepath.Dir(r.Archives), v.File))
	}
	save()
	if e := os.WriteFile(filepath.Join(filepath.Dir(archives[0]), "unrelated"), []byte("retain"), 0600); e != nil {
		t.Fatal(e)
	}
	save()
	if e := os.WriteFile(filepath.Join(filepath.Dir(archives[1]), receiptName), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	b.SecretRef = "{{secret.OLD}}"
	save()
	b.SecretRef = "{{secret.TEST}}"
	save()
	save()
	folder := filepath.Join(r.Archives, b.TaskID)
	marker := filepath.Join(folder, "20190101T000000.000000000Z-"+rand.Text())
	if e := os.Symlink(filepath.Dir(archives[3]), marker); e != nil {
		t.Fatal(e)
	}
	b.Keep = 2
	disabled.Store(true)
	if _, err := backupOnce(r, b); err == nil {
		t.Fatal("ignored server error")
	}
	for _, p := range archives {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("premature deletion", err)
		}
	}
	disabled.Store(false)
	save()
	for i, p := range archives {
		_, e := os.Stat(p)
		if (i == 3) != os.IsNotExist(e) {
			t.Fatal("wrong rotation", i)
		}
	}
	if _, err := os.Lstat(marker); err != nil {
		t.Fatal("symlink deleted")
	}
}

func TestAuthAndDestinationComposition(t *testing.T) {
	const payload = "report"
	key := rand.Text()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/time":
			io.WriteString(w, `{"timestamp":555}`)
		case "/api/backup":
			if req.Header.Get("X-Backup-Signature") == "" {
				t.Error("no signature")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(make([]byte, 64))
		case "/report":
			if req.Header.Get("Authorization") != "Bearer "+key && req.Header.Get("X-Test-Token") != key {
				t.Error("missing header")
			}
			io.WriteString(w, payload)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	r, b := testArchive(t, srv)
	r.Downloads = filepath.Join(filepath.Dir(r.Archives), "downloads")
	if err := os.Mkdir(r.Downloads, 0700); err != nil {
		t.Fatal(err)
	}
	b.SigningKey = key
	encrypted, e := backupOnce(r, b)
	if e != nil {
		t.Fatal(e)
	}
	// Switch the same task to an ordinary archive. Neither retention scope
	// may consume the other, even if the key reference is identical.
	a := b.action()
	a.Request.URL = srv.URL + "/report"
	a.Auth.Type = "bearer"
	a.Auth.Signing = nil
	a.Output.SaveAs, a.Output.MinBytes, a.Output.MediaType = "", 0, ""
	a.Output.Keep = 2
	var files []string
	for range 3 {
		a.Request.RunID = rand.Text()
		v, err := r.Do(context.Background(), a)
		if err != nil || v.Size != int64(len(payload)) || !strings.HasSuffix(v.File, "/"+payloadName) {
			t.Fatal(v, err)
		}
		if err := VerifyStored(context.Background(), filepath.Dir(r.Archives), "download", b.TaskID, a.Request.RunID, v); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(filepath.Dir(r.Archives), v.File)
		files = append(files, f)
		meta, _ := os.ReadFile(filepath.Join(filepath.Dir(f), receiptName))
		if bytes.Contains(meta, []byte(key)) || bytes.Contains(meta, []byte(srv.URL)) || !bytes.Contains(meta, []byte(httpArchive)) {
			t.Fatal("unexpected receipt")
		}
	}
	for i, f := range files {
		if _, err := os.Stat(f); os.IsNotExist(err) != (i == 0) {
			t.Error("wrong retention result", i)
		}
	}
	for _, typ := range []string{"download"} {
		if err := VerifyStored(context.Background(), filepath.Dir(r.Archives), typ, b.TaskID, b.RunID, encrypted); err != nil {
			t.Fatal(err)
		}
	}
	a.Request.RunID = rand.Text()
	a.Output.SHA256 = strings.Repeat("a", 64)
	if _, err := r.Do(context.Background(), a); err == nil {
		t.Error("invalid digest accepted")
	}
	a.Auth.Type = "header"
	a.Auth.Header = "X-Test-Token"
	a.Output = &plan.Output{Type: "file", MaxMB: 1, SaveAs: "report.txt"}
	if v, err := r.Do(context.Background(), a); err != nil || v.File != "report.txt" {
		t.Fatal(err)
	}
	a = b.action()
	a.Output = &plan.Output{Type: "file", MinBytes: 29, MaxMB: 1, SaveAs: "private.bwenc"}
	if v, err := r.Do(context.Background(), a); err != nil || v.File != "private.bwenc" || v.Size != 64 {
		t.Fatal(err, v)
	}
	a.Output.Connections, a.Output.ChunkMB = 2, 1
	a.Output.SaveAs = "second.bin"
	if result, err := r.Do(context.Background(), a); err != nil || result.Size != 64 || result.Transfer.Mode != "single" {
		t.Fatal(result, err)
	}

}

func TestOrdinaryArchiveScopes(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "report-data") }))
	defer srv.Close()
	r, b := testArchive(t, srv)
	spec := plan.Spec{Name: "report", Action: plan.Action{Type: "http", Request: &plan.Request{Method: "GET", URL: srv.URL, Headers: []plan.Header{{Name: "X-Report", Value: "first"}}}, Output: &plan.Output{Type: "archive", Keep: 2}}}
	spec.Defaults()
	var paths []string
	for _, header := range []string{"first", "second", "second", "second"} {
		spec.Action.Request.Headers[0].Value = header
		a, err := spec.Render(plan.Variables{Time: time.Now(), TaskID: b.TaskID, RunID: rand.Text()})
		if err != nil {
			t.Fatal(err)
		}
		v, err := r.Do(context.Background(), a)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, filepath.Join(filepath.Dir(r.Archives), v.File))
	}
	for i, file := range paths {
		_, err := os.Stat(file)
		if (i == 1) != os.IsNotExist(err) {
			t.Fatal("unexpected cleanup", i, err)
		}
	}
}
