package run

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestArchiveParts(t *testing.T) {
	data := partsFixture(3<<20 + 19)
	var partial atomic.Bool
	var random atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		if !random.Load() {
			w.Header().Set("ETag", `"snapshot"`)
		}
		if partial.Load() && strings.HasPrefix(r.Header.Get("Range"), "bytes=3145728-") {
			w.WriteHeader(403)
			return
		}
		http.ServeContent(w, r, "file.dat", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	r := Runner{AllowPrivate: true, Pool: NewDownloadPool(1), Archives: filepath.Join(base, "archives")}
	spec := partRequest(server.URL)
	spec.Type, spec.SaveAs, spec.TaskID, spec.Keep = "archive", "item.dat", rand.Text(), 2
	spec.MediaType = "application/octet-stream"
	spec.Resume = true
	spec.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	ctx := context.Background()
	get := func(ok bool) Result {
		t.Helper()
		spec.RunID = rand.Text()
		v, e := doFile(ctx, r, spec)
		if (e == nil) != ok || !ok && v.File != "" {
			t.Fatal(v, e)
		}
		if ok {
			if err := VerifyStored(ctx, base, "download", spec.TaskID, spec.RunID, v); err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(v.File, "/item.dat") || v.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal(v)
			}
		}
		return v
	}
	// A single in-flight request and failure on the last chunk ensure at
	// least one reusable checkpoint. The test covers both cleanup paths.
	spec.Connections = 2
	partial.Store(true)
	get(false)
	if !HasTaskCheckpoint(base, spec.TaskID) {
		t.Fatal("missing archive checkpoint")
	}
	if err := ClearTaskCheckpoint(base, spec.TaskID); err != nil || HasTaskCheckpoint(base, spec.TaskID) {
		t.Fatal("clear", err)
	}
	get(false)
	partial.Store(false)
	resumed := get(true)
	if resumed.Transfer.Reused == 0 || HasTaskCheckpoint(base, spec.TaskID) {
		t.Fatal(resumed.Transfer)
	}
	spec.Resume = false
	spec.SHA256 = ""
	random.Store(true)
	spec.RangePolicy = "strict"
	get(false)
	spec.RangePolicy = "auto"
	if get(true).Transfer.Mode != "archive" {
		t.Fatal("expected fallback")
	}
	spec.RangePolicy = "range"
	v := get(true)
	if v.Transfer.Mode != "parts" || v.Transfer.Completed != 4 {
		t.Fatal(v.Transfer)
	}
	if _, e := os.Stat(filepath.Join(base, resumed.File)); !os.IsNotExist(e) {
		t.Fatal("rotation", e)
	}
	spec.MediaType = "application/json"
	get(false)
	spec.MediaType = ""
	spec.MinBytes = int64(len(data) + 1)
	get(false)
	if _, e := os.Stat(filepath.Join(base, v.File)); e != nil {
		t.Fatal("failed run touched latest snapshot")
	}
}
