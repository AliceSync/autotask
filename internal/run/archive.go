package run

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"autotask/internal/plan"
)

const (
	archiveFormat = "autotask/bitwarden-go-ciphertext/v1"
	httpArchive   = "autotask/http-archive/v1"
	payloadName   = "payload.bin"
	archiveDate   = "20060102T150405.000000000Z"
	cipherName    = "backup.bwenc"
	sumsName      = "SHA256SUMS.txt"
	receiptName   = "receipt.json"
)

var (
	archiveID     = regexp.MustCompile(`^[A-Z2-7]{16,64}$`)
	archiveName   = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{9}Z-[A-Z2-7]{16,64}$`)
	digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errArchive    = errors.New("归档目录或写入失败，请检查私有目录权限与剩余磁盘空间")
)

type receipt struct {
	Format    string    `json:"format"`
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

func payloadFile(format string) string {
	if format == archiveFormat {
		return cipherName
	}
	return payloadName
}

func (r Runner) archive(ctx context.Context, client *http.Client, msg *http.Request, a plan.Action) (Result, error) {
	var out Result
	req, opts := a.Request, a.Output
	if !archiveID.MatchString(req.TaskID) || !archiveID.MatchString(req.RunID) || opts.MaxMB < 1 || opts.MaxMB > 4096 || opts.Keep < 0 || opts.Keep == 1 || opts.Keep > 1000 {
		return out, errArchive
	}
	root, err := archiveFolder(r.Backups, req.TaskID)
	if err != nil {
		return out, err
	}
	defer root.Close()
	info(ctx).start("archive", 0, 1, "")
	resp, err := client.Do(msg)
	if err != nil {
		return out, networkError(err)
	}
	defer resp.Body.Close()
	out.Protocol = resp.Proto
	out.HTTPStatus = resp.StatusCode
	ok, e := plan.MatchStatus(req.Expect, resp.StatusCode)
	if e != nil || !ok || resp.StatusCode == 206 || resp.Header.Get("Content-Range") != "" || !identityResponse(resp) {
		return out, fmt.Errorf("HTTP %d 状态、范围或编码不符合归档配置，未保存", resp.StatusCode)
	}
	source, _ := json.Marshal([]string{req.Method, req.URL, resp.Request.URL.String(), req.ArchiveScope})
	kind, origin := httpArchive, string(source)
	if a.Signed() {
		if err := validateCiphertext(resp); err != nil {
			return out, err
		}
		kind = archiveFormat
		origin, err = plan.BackupRoot(req.URL)
		if err != nil {
			return out, err
		}
	}
	ref := ""
	if a.Auth != nil {
		ref = a.Auth.SecretRef
	}
	meta := receipt{Format: kind, Task: req.TaskID, Run: req.RunID, ServerID: fmt.Sprintf("%x", sha256.Sum256([]byte(origin))), SecretRef: ref}
	info(ctx).start("archive", resp.ContentLength, 1, "")
	return saveArchive(ctx, root, *opts, meta, resp, out)
}

// Publish a snapshot as a directory, so readers never see a digest or
// manifest without the complete, original byte stream it refers to.
func saveArchive(ctx context.Context, root *os.Root, b plan.Output, rec receipt, resp *http.Response, out Result) (Result, error) {
	payload := payloadFile(rec.Format)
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
	f, err := stage.OpenFile(payload, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return out, errArchive
	}
	defer f.Close()
	n, sum, err := receiveStream(ctx, resp, f, int64(b.MaxMB)<<20)
	resp.Body.Close()
	if err != nil {
		return out, err
	}
	// Nonce + tag + nonempty JSON. This is a shape check only, not AEAD
	// authentication. No code in this package opens the encrypted payload.
	if rec.Format == archiveFormat && n <= 28 {
		return out, errCipherLength
	}
	if b.SHA256 != "" && !strings.EqualFold(sum, b.SHA256) {
		return out, errors.New("归档 SHA-256 不匹配，已丢弃临时文件")
	}
	if f.Sync() != nil || f.Close() != nil {
		return out, errArchive
	}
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
	out.File = filepath.Join("backups", rec.Task, name, payload)
	out.Size = n
	out.SHA256 = sum
	out.Summary = fmt.Sprintf("已保存版本归档 · %d 字节", n)
	if rec.Format == archiveFormat {
		out.Summary = fmt.Sprintf("已归档原始密文 · %d 字节 · 未解密", n)
	}
	if syncFolder(root) != nil {
		out.Summary += " · 目录刷盘未确认，已跳过清理"
		return out, nil
	}
	if b.Keep > 0 {
		removed, ok := rotate(ctx, root, name, rec, b.Keep)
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
	payload := payloadFile(cur.Format)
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
		r.SecretRef != cur.SecretRef || name != r.Created.UTC().Format(archiveDate)+"-"+r.Run || r.Size != size || (r.Format == archiveFormat && size <= 28) || !digestPattern.MatchString(r.SHA256) {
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
		if ctx.Err() != nil || !isOurs(root, name, rec) || !removeSnapshot(root, name, payloadFile(rec.Format)) {
			return removed, false
		}
		removed++
	}
	if removed > 0 && syncFolder(root) != nil {
		return removed, false
	}
	return removed, true
}
