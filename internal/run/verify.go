package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"syscall"

	"autotask/internal/plan"
)

func hashFile(ctx context.Context, f *os.File, size int64) (string, error) {
	return hashSpan(ctx, f, 0, size)
}
func hashSpan(ctx context.Context, f *os.File, base, size int64) (string, error) {
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		want := min(int64(len(buf)), size-offset)
		n, err := f.ReadAt(buf[:want], base+offset)
		if err != nil || int64(n) != want {
			return "", errPartial
		}
		h.Write(buf[:n])
		offset += int64(n)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyStored accepts the result of an existing run, never a user-supplied
// path. Do not reveal a new digest or any contents if a file no longer matches.
func VerifyStored(ctx context.Context, base, kind, taskID, runID string, v Result) error {
	missing := errors.New("未找到原文件或文件不再是私有普通文件，可能已清理、移动或替换")
	changed := errors.New("文件大小或 SHA-256 与原运行记录不符")
	if v.Size < 0 || v.Size > 4096<<20 || !digestPattern.MatchString(v.SHA256) {
		return missing
	}
	var parts []string
	switch {
	case kind == "backup" || (kind == "download" && strings.HasPrefix(v.File, "backups/")):
		parts = strings.Split(v.File, "/")
		if len(parts) != 4 || parts[0] != "backups" || parts[1] != taskID || !archiveID.MatchString(taskID) || !archiveID.MatchString(runID) ||
			!archiveName.MatchString(parts[2]) || !strings.HasSuffix(parts[2], "-"+runID) || (parts[3] != cipherName && (kind == "backup" || parts[3] != payloadName)) {
			return missing
		}
	case kind == "download":
		if plan.CheckFilename(v.File) != nil {
			return missing
		}
		parts = []string{"downloads", v.File}
	default:
		return missing
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return missing
	}
	defer root.Close()
	for _, dir := range parts[:len(parts)-1] {
		st, e := root.Lstat(dir)
		if e != nil || !private(st, true) {
			return missing
		}
		root, e = root.OpenRoot(dir)
		if e != nil {
			return missing
		}
		defer root.Close()
	}
	name := parts[len(parts)-1]
	st, e := root.Lstat(name)
	if e != nil || !private(st, false) {
		return missing
	}
	if st.Size() != v.Size {
		return changed
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return missing
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !private(before, false) || !os.SameFile(st, before) {
		return missing
	}
	sum, err := hashFile(ctx, f, v.Size)
	if ctx.Err() != nil {
		return errors.New("文件校验已取消或超时")
	}
	after, e := root.Lstat(name)
	if err != nil || e != nil || !private(after, false) || !os.SameFile(before, after) || after.Size() != v.Size || !after.ModTime().Equal(before.ModTime()) || sum != v.SHA256 {
		return changed
	}
	return nil
}
