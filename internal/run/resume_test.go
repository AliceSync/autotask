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

	"autotask/internal/plan"
)

func TestCheckpointResume(t *testing.T) {
	b := partsFixture(3<<20 + 177)
	for _, tc := range []struct {
		mode   string
		reused int
	}{
		{"ordinary", 2}, {"damaged-part", 1}, {"new-version", 0}, {"new-index", 0}, {"explicit-clear", 0}, {"wrong-sha", 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var fetched atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// A cancelled client may return before its last request reaches
				// this handler. Attribute requests by their own phase header,
				// never by a shared flag that may have changed in the meantime.
				resuming := r.Header.Get("X-Test-Phase") == "second"
				etag := `"ver-1"`
				if resuming && tc.mode == "new-version" {
					etag = `"ver-2"`
				}
				w.Header().Set("ETag", etag)
				if r.Header.Get("Range") != "bytes=0-0" {
					var start int
					if n, e := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-", &start); n != 1 || e != nil {
						t.Error("missing Range")
						return
					}
					if !resuming && start >= 2<<20 {
						<-r.Context().Done()
						return
					}
					if resuming {
						fetched.Add(1)
					}
				}
				http.ServeContent(w, r, "asset.bin", time.Time{}, bytes.NewReader(b))
			}))
			defer srv.Close()
			dir := t.TempDir()
			r := Runner{Downloads: dir, Pool: NewDownloadPool(2), AllowPrivate: true}
			d := partRequest(srv.URL + "/file?fixture=do-not-store")
			d.TaskID = rand.Text()
			d.SHA256 = fmt.Sprintf("%x", sha256.Sum256(b))
			d.Resume = true
			// Only two issuing workers until the checkpoint has been made.
			// Otherwise both permits could go to intentionally blocked ranges.
			d.Connections = 2
			p := &Progress{}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			ended := make(chan error, 1)
			go func() { _, err := doFile(WithProgress(ctx, p), r, d); ended <- err }()
			for {
				if state := p.Snapshot(); state != nil && state.Completed >= 2 {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("failed to receive complete chunks")
				case <-time.After(3 * time.Millisecond):
				}
			}
			cancel()
			if err := <-ended; err == nil {
				t.Fatal("cancel succeeded as download")
			}
			if !HasCheckpoint(dir, d.TaskID) {
				t.Fatal("no checkpoint")
			}
			data, index := cacheNames(d.TaskID)
			for _, name := range []string{data, index} {
				st, e := os.Stat(filepath.Join(dir, name))
				if e != nil || st.Mode().Perm() != 0600 {
					t.Fatal("not private")
				}
			}
			idx, e := os.ReadFile(filepath.Join(dir, index))
			if e != nil || bytes.Contains(idx, []byte("do-not-store")) || bytes.Contains(idx, []byte("ver-1")) {
				t.Fatal("checkpoint contains request metadata")
			}
			switch tc.mode {
			case "damaged-part":
				f, err := os.OpenFile(filepath.Join(dir, data), os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.WriteAt([]byte{b[11] ^ 255}, 11)
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
			case "new-index":
				if e = os.Truncate(filepath.Join(dir, index), 29); e != nil {
					t.Fatal(e)
				}
			case "explicit-clear":
				if err := ClearCheckpoint(dir, d.TaskID); err != nil || HasCheckpoint(dir, d.TaskID) {
					t.Fatal("clear", err)
				}
			case "wrong-sha":
				d.SHA256 = strings.Repeat("0", 64)
			}
			d.Headers = append(d.Headers, plan.Header{Name: "X-Test-Phase", Value: "second"})
			d.Connections = 4
			// A fresh runner has no in-memory state from the cancelled job.
			r = Runner{Downloads: dir, Pool: NewDownloadPool(3), AllowPrivate: true}
			v, e := doFile(context.Background(), r, d)
			if HasCheckpoint(dir, d.TaskID) {
				t.Fatal("checkpoint remained after completion")
			}
			if tc.mode == "wrong-sha" {
				files, _ := os.ReadDir(dir)
				if e == nil || len(files) > 0 {
					t.Fatal("kept corrupt result")
				}
				return
			}
			if e != nil || v.Transfer.Reused != tc.reused || int(fetched.Load()) != 4-tc.reused || v.Transfer.Received != int64(len(b)) {
				t.Fatalf("unexpected reuse %v %+v, %d remote pieces", e, v.Transfer, fetched.Load())
			}
			checkSaved(t, r, b)
		})
	}
}

func TestClearCheckpointRejectsLinks(t *testing.T) {
	root := t.TempDir()
	id := rand.Text()
	data, _ := cacheNames(id)
	target := filepath.Join(root, "keep")
	if err := os.WriteFile(target, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, data)); err != nil {
		t.Fatal(err)
	}
	if ClearCheckpoint(root, id) == nil || ClearCheckpoint(root, "../") == nil {
		t.Fatal("accepted unexpected cache")
	}
	b, e := os.ReadFile(target)
	if e != nil || string(b) != "preserve" {
		t.Fatal("damaged unrelated file")
	}
}
