package run

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyOnlyRecordedArtifacts(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	dir := filepath.Join(base, "downloads")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	f := filepath.Join(dir, "file.bin")
	expected := []byte("first")
	write := func(name string, data []byte) {
		if e := os.WriteFile(name, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(f, expected)
	rec := Result{Size: 5, File: "file.bin", SHA256: fmt.Sprintf("%x", sha256.Sum256(expected))}
	verify := func() error { return VerifyStored(ctx, base, "download", "", "", rec) }
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if VerifyStored(stopped, base, "download", "", "", rec) == nil {
		t.Fatal("ignored cancellation")
	}
	write(f, []byte("other"))
	if verify() == nil {
		t.Error("same-size change missed")
	}
	write(f, []byte("longer"))
	if verify() == nil {
		t.Error("size change missed")
	}
	if e := os.Remove(f); e != nil {
		t.Fatal(e)
	}
	if verify() == nil {
		t.Error("missing file accepted")
	}
	real := filepath.Join(dir, "other")
	write(real, expected)
	if e := os.Symlink("other", f); e != nil {
		t.Fatal(e)
	}
	if verify() == nil {
		t.Error("followed symlink")
	}
	if VerifyStored(ctx, base, "backup", "", "", rec) == nil {
		t.Error("wrong format")
	}
	rec.File = "../file.bin"
	if verify() == nil {
		t.Error("unsafe file accepted")
	}
}
