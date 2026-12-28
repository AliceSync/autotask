package run

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	httpArchive = "autotask/http-archive/v1"
	payloadName = "payload.bin"
	archiveDate = "20060102T150405.000000000Z"
	sumsName    = "SHA256SUMS.txt"
	receiptName = "receipt.json"
)

var (
	archiveID     = regexp.MustCompile(`^[A-Z2-7]{16,64}$`)
	archiveName   = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{9}Z-[A-Z2-7]{16,64}$`)
	digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errArchive    = errors.New("归档目录或写入失败，请检查私有目录权限与剩余磁盘空间")
)

type receipt struct {
	Format    string    `json:"format"`
	Filename  string    `json:"filename"`
	Task      string    `json:"task"`
	Run       string    `json:"run"`
	Created   time.Time `json:"created"`
	ServerID  string    `json:"serverID"`
	SecretRef string    `json:"secretRef"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
}

func private(st os.FileInfo, dir bool) bool {
	if st == nil || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return false
	}
	if dir {
		return st.IsDir()
	}
	return st.Mode().IsRegular() && st.Sys().(*syscall.Stat_t).Nlink == 1
}

func archiveFolder(path, id string) (*os.Root, error) {
	if !archiveID.MatchString(id) || path == "" {
		return nil, errArchive
	}
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errArchive
	}
	st, err := os.Lstat(path)
	if err != nil || !private(st, true) {
		return nil, errArchive
	}
	base, err := os.OpenRoot(path)
	if err != nil {
		return nil, errArchive
	}
	defer base.Close()
	if err = base.Mkdir(id, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errArchive
	}
	st, err = base.Lstat(id)
	if err != nil || !private(st, true) {
		return nil, errArchive
	}
	root, err := base.OpenRoot(id)
	if err != nil {
		return nil, errArchive
	}
	return root, nil
}

func writeReceipt(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errArchive
	}
	defer f.Close()
	if _, err = f.Write(data); err != nil || f.Sync() != nil || f.Close() != nil {
		return errArchive
	}
	return nil
}
func syncFolder(root *os.Root) error {
	d, e := root.Open(".")
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

// Prepare a receipt and manifest in a private directory. The validated file
// and its metadata become visible together through a single directory rename.
func publishArchive(ctx context.Context, root *os.Root, work *staging, rec receipt, keep int, out Result) (Result, error) {
	payload := rec.Filename
	temp := ".part-" + rand.Text()
	if err := root.Mkdir(temp, 0700); err != nil {
		return out, errArchive
	}
	published := false
	defer func() {
		if !published {
			removeSnapshot(root, temp, payload)
		}
	}()
	stage, err := root.OpenRoot(temp)
	if err != nil {
		return out, errArchive
	}
	defer stage.Close()
	if err = root.Rename(work.name, filepath.Join(temp, payload)); err != nil {
		return out, errArchive
	}
	work.keep = false
	n, sum := out.Size, out.SHA256
	rec.Created, rec.Size, rec.SHA256 = time.Now().UTC(), n, sum
	meta, err := json.MarshalIndent(rec, "", "  ")
	if err != nil || writeReceipt(stage, receiptName, append(meta, '\n')) != nil || writeReceipt(stage, sumsName, []byte(sum+"  "+payload+"\n")) != nil || syncFolder(stage) != nil {
		return out, errArchive
	}
	name := rec.Created.Format(archiveDate) + "-" + rec.Run
	if _, e := root.Lstat(name); !errors.Is(e, os.ErrNotExist) {
		return out, errArchive
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err = root.Rename(temp, name); err != nil {
		return out, errArchive
	}
	published = true
	out.File = filepath.Join("archives", rec.Task, name, payload)
	out.Size = n
	out.SHA256 = sum
	out.Summary = fmt.Sprintf("已保存版本归档 · %d 字节", n)
	if syncFolder(root) != nil {
		out.Summary += " · 目录刷盘未确认，已跳过清理"
		return out, nil
	}
	if keep > 0 {
		removed, ok := rotate(ctx, root, name, rec, keep)
		if removed > 0 {
			out.Summary += fmt.Sprintf(" · 已清理 %d 份历史", removed)
		}
		if !ok {
			out.Summary += " · 部分历史未清理，请检查归档目录"
		}
	}
	return out, nil
}

// Strictly scoped retention. Only exact, self-consistent snapshots for this
// task, endpoint and secret reference qualify. Never recurse into user files.
func isOurs(root *os.Root, name string, cur receipt) bool {
	if !archiveName.MatchString(name) {
		return false
	}
	st, err := root.Lstat(name)
	if err != nil || !private(st, true) {
		return false
	}
	d, e := root.OpenRoot(name)
	if e != nil {
		return false
	}
	defer d.Close()
	list, e := d.Open(".")
	if e != nil {
		return false
	}
	entries, e := list.ReadDir(4)
	list.Close()
	if (e != nil && !errors.Is(e, io.EOF)) || len(entries) != 3 {
		return false
	}
	payload := cur.Filename
	for _, file := range []string{receiptName, sumsName, payload} {
		st, e = d.Lstat(file)
		if e != nil || !private(st, false) || file != payload && st.Size() > 2048 {
			return false
		}
	}
	size := st.Size()
	raw, e := d.ReadFile(receiptName)
	if e != nil {
		return false
	}
	var r receipt
	if json.Unmarshal(raw, &r) != nil || r.Format != cur.Format || r.Task != cur.Task || r.ServerID != cur.ServerID ||
		r.SecretRef != cur.SecretRef || name != r.Created.UTC().Format(archiveDate)+"-"+r.Run || r.Size != size || r.Filename != payload || !digestPattern.MatchString(r.SHA256) {
		return false
	}
	sums, e := d.ReadFile(sumsName)
	return e == nil && bytes.Equal(sums, []byte(r.SHA256+"  "+payload+"\n"))
}
func removeSnapshot(root *os.Root, name, payload string) bool {
	dir, err := root.OpenRoot(name)
	if err != nil {
		return false
	}
	defer dir.Close()
	for _, file := range []string{payload, sumsName, receiptName} {
		if err := dir.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return root.Remove(name) == nil
}
func rotate(ctx context.Context, root *os.Root, current string, rec receipt, keep int) (int, bool) {
	if keep < 2 {
		return 0, false
	}
	list, err := root.Open(".")
	if err != nil {
		return 0, false
	}
	defer list.Close()
	var older []string
	for {
		entries, err := list.ReadDir(100)
		for _, ent := range entries {
			if ctx.Err() != nil {
				return 0, false
			}
			if ent.Name() == current || !ent.IsDir() || !isOurs(root, ent.Name(), rec) {
				continue
			}
			// If the wall clock moved backwards, preserve all earlier
			// snapshots instead of guessing which is safe to rotate.
			if strings.Compare(ent.Name(), current) >= 0 {
				return 0, false
			}
			older = append(older, ent.Name())
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, false
		}
	}
	slices.Sort(older)
	removed := 0
	for _, name := range older[:max(0, len(older)+1-keep)] {
		if ctx.Err() != nil || !isOurs(root, name, rec) || !removeSnapshot(root, name, rec.Filename) {
			return removed, false
		}
		removed++
	}
	if removed > 0 && syncFolder(root) != nil {
		return removed, false
	}
	return removed, true
}
