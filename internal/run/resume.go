package run

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"autotask/internal/plan"
)

// A private checkpoint is scoped to one task and only permitted with a
// user-supplied whole-file SHA-256. The index stores no URL or request data.
// Partial or stale index entries cost a re-download, never a skipped check.
const resumeMagic = "AutoTask-parts-v1\n"
const indexStart = int64(len(resumeMagic) + 64 + 1)
const entrySize = 64

var errCheckpoint = errors.New("续传缓存不可用，请检查下载目录权限或清除该任务的缓存")

func cacheNames(id string) (string, string) {
	return ".resume-" + id + ".data", ".resume-" + id + ".index"
}

// Check both destinations even if the task was edited since a failure.
// Never create an archive directory just to look for a partial file.
func HasTaskCheckpoint(base, id string) bool {
	if !archiveID.MatchString(id) {
		return false
	}
	if HasCheckpoint(filepath.Join(base, "downloads"), id) {
		return true
	}
	folder := filepath.Join(base, "archives")
	for _, name := range []string{folder, filepath.Join(folder, id)} {
		st, e := os.Lstat(name)
		if e != nil || !private(st, true) {
			return false
		}
	}
	return HasCheckpoint(filepath.Join(folder, id), id)
}
func ClearTaskCheckpoint(base, id string) error {
	if err := ClearCheckpoint(filepath.Join(base, "downloads"), id); err != nil {
		return err
	}
	folder := filepath.Join(base, "archives")
	for _, name := range []string{folder, filepath.Join(folder, id)} {
		st, e := os.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		if e != nil || !private(st, true) {
			return errCheckpoint
		}
	}
	return ClearCheckpoint(filepath.Join(folder, id), id)
}
func HasCheckpoint(downloads, id string) bool {
	if !archiveID.MatchString(id) {
		return false
	}
	_, index := cacheNames(id)
	st, e := os.Lstat(filepath.Join(downloads, index))
	return e == nil && private(st, false)
}
func ClearCheckpoint(downloads, id string) error {
	if !archiveID.MatchString(id) {
		return errCheckpoint
	}
	root, err := os.OpenRoot(downloads)
	if err != nil {
		return errCheckpoint
	}
	defer root.Close()
	return dropCheckpoint(root, id)
}
func dropCheckpoint(root *os.Root, id string) error {
	data, index := cacheNames(id)
	for _, name := range []string{data, index} {
		st, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		// A crash between the no-clobber link and unlink can leave a
		// second reference. Unlink only the hidden name, never write to it.
		if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0077 != 0 {
			return errCheckpoint
		}
	}
	for _, name := range []string{data, index} {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errCheckpoint
		}
	}
	return nil
}

type staging struct {
	root        *os.Root
	name        string
	file, index *os.File
	id          string
	keep        bool
}

func (s *staging) close() {
	if s.keep {
		_ = s.file.Sync()
		_ = s.index.Sync()
	}
	if s.file != nil {
		_ = s.file.Close()
	}
	if s.index != nil {
		_ = s.index.Close()
	}
	if !s.keep {
		if s.id != "" {
			_ = dropCheckpoint(s.root, s.id)
		} else {
			_ = s.root.Remove(s.name)
		}
	}
}

func stageDownload(root *os.Root, req plan.Transfer, p *partPlan) (*staging, error) {
	s := &staging{root: root}
	var err error
	if !req.Resume || p == nil {
		s.name = ".part-" + rand.Text()
		s.file, err = root.OpenFile(s.name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, errors.New("无法创建下载临时文件")
		}
		return s, nil
	}
	if !archiveID.MatchString(req.TaskID) || !digestPattern.MatchString(strings.ToLower(req.SHA256)) {
		return nil, errCheckpoint
	}
	s.id = req.TaskID
	data, index := cacheNames(req.TaskID)
	s.name = data
	identity := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s/%s", p.total, p.chunk, strings.ToLower(req.SHA256), p.etag)))
	header := resumeMagic + fmt.Sprintf("%x\n", identity)
	count := (p.total + p.chunk - 1) / p.chunk
	idx, ie := root.Lstat(index)
	body, be := root.Lstat(data)
	if ie == nil && be == nil && private(idx, false) && private(body, false) && body.Size() == p.total && idx.Size() == indexStart+count*entrySize {
		s.index, err = root.OpenFile(index, os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, errCheckpoint
		}
		b := make([]byte, indexStart)
		if _, err = s.index.ReadAt(b, 0); err == nil && string(b) == header {
			s.file, err = root.OpenFile(data, os.O_RDWR|syscall.O_NONBLOCK, 0)
			if err != nil {
				_ = s.index.Close()
				return nil, errCheckpoint
			}
			fresh, e := s.file.Stat()
			current, e2 := s.index.Stat()
			if e != nil || e2 != nil || !private(fresh, false) || !private(current, false) || !os.SameFile(fresh, body) || !os.SameFile(current, idx) {
				_ = s.index.Close()
				_ = s.file.Close()
				return nil, errCheckpoint
			}
			s.keep = true
			return s, nil
		}
		_ = s.index.Close()
	}
	if err = dropCheckpoint(root, s.id); err != nil {
		return nil, err
	}
	s.index, err = root.OpenFile(index, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, errCheckpoint
	}
	if _, err = io.WriteString(s.index, header); err != nil || s.index.Truncate(indexStart+count*entrySize) != nil {
		s.close()
		return nil, errCheckpoint
	}
	s.file, err = root.OpenFile(data, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		_ = s.index.Close()
		_ = root.Remove(index)
		return nil, errCheckpoint
	}
	s.keep = true
	return s, nil
}

func (s *staging) valid(ctx context.Context, part, start, size int64) bool {
	if s.index == nil {
		return false
	}
	var entry [entrySize]byte
	if _, e := s.index.ReadAt(entry[:], indexStart+part*entrySize); e != nil || !digestPattern.Match(entry[:]) {
		return false
	}
	actual, err := hashSpan(ctx, s.file, start, size)
	return err == nil && actual == string(entry[:])
}
func (s *staging) mark(ctx context.Context, part, start, size int64) error {
	if s.index == nil {
		return nil
	}
	sum, err := hashSpan(ctx, s.file, start, size)
	if err != nil {
		return err
	}
	if _, err = s.index.WriteAt([]byte(sum), indexStart+part*entrySize); err != nil {
		return errCheckpoint
	}
	return nil
}
