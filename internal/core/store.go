// Package core owns durable state and serializes scheduler decisions.
package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"autotask/internal/plan"
)

const (
	schemaVersion = 4
	maxTasks      = 250
	maxHistory    = 300
	maxConfig     = 8 << 20
	maxState      = 64 << 20
)

type state struct {
	Permissions   permissionChoices `json:"permissions"`
	Settings      Settings          `json:"settings"`
	Sequence      uint64            `json:"sequence,omitempty"`
	Limits        *Limits           `json:"limits,omitempty"`
	Version       int               `json:"version"`
	Paused        bool              `json:"paused"`
	Tasks         []plan.Task       `json:"tasks"`
	Runs          []Record          `json:"runs"`
	Vault         map[string]string `json:"vault"`
	Streams       map[string]string `json:"streams,omitempty"`
	Inbox         []storedItem      `json:"inbox,omitempty"`
	InboxRevision uint64            `json:"inboxRevision,omitempty"`
	// Private comparison digests, never included in task definitions or UI state.
	LastSent map[string]string `json:"lastSent,omitempty"`
}

// The nested definition and result fields are immutable after submission.
func (s state) clone() state {
	s.Tasks = slices.Clone(s.Tasks)
	s.Runs = slices.Clone(s.Runs)
	s.Vault = maps.Clone(s.Vault)
	s.LastSent = maps.Clone(s.LastSent)
	s.Streams = maps.Clone(s.Streams)
	s.Inbox = slices.Clone(s.Inbox)
	return s
}
func (s *state) trim() {
	if len(s.Inbox) > maxInbox {
		s.Inbox = slices.Delete(s.Inbox, maxInbox, len(s.Inbox))
	}
	finished := 0
	s.Runs = slices.DeleteFunc(s.Runs, func(rec Record) bool {
		if rec.Ended == nil {
			return false
		}
		finished++
		return finished > maxHistory
	})
}

type store struct {
	sequence     uint64
	journalReady bool
	frames       int
	journalBytes int64
	path         string
	lock         *os.File
	aead         cipher.AEAD
}

func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("请为数据使用本人所有、非软链接的私有目录（权限 0700） %s", path)
	}
	return nil
}
func openStore(path string) (*store, state, error) {
	var s state
	if err := privateDir(path); err != nil {
		return nil, s, err
	}
	lock, err := os.OpenFile(filepath.Join(path, "instance.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, s, err
	}
	ok := false
	defer func() {
		if !ok {
			lock.Close()
		}
	}()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_NB|syscall.LOCK_EX); err != nil {
		return nil, s, errors.New("数据目录已被其他实例占用或不支持文件锁")
	}
	db := &store{path: path, lock: lock}
	f, err := os.OpenFile(filepath.Join(path, "state.json"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		s = state{Version: schemaVersion, Tasks: []plan.Task{}, Runs: []Record{}, Vault: map[string]string{}}
	} else if err != nil {
		return nil, s, err
	} else {
		defer f.Close()
		info, e := f.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxState {
			return nil, s, errors.New("数据文件权限、格式或大小异常")
		}
		dec := json.NewDecoder(io.LimitReader(f, maxState))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&s); err != nil || dec.Decode(new(any)) != io.EOF || s.Vault == nil || s.Tasks == nil || s.Runs == nil {
			return nil, s, errors.New("无法读取状态文件，已保留原件，请核对数据目录及格式")
		}
		if s.Version != schemaVersion {
			return nil, s, fmt.Errorf("私有状态版本为 %d，本版需要 %d。已保留原文件，请用 -data 指定新的空目录", s.Version, schemaVersion)
		}
	}
	if err := privateDir(filepath.Join(path, "downloads")); err != nil {
		return nil, s, err
	}
	if err = db.recoverJournal(&s); err != nil {
		return nil, s, err
	}
	keyPath := filepath.Join(path, "vault.key")
	key, err := readKey(keyPath)
	if errors.Is(err, os.ErrNotExist) && len(s.Vault) == 0 && len(s.Streams) == 0 && len(s.Inbox) == 0 {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err == nil {
			err = atomicWrite(path, "vault.key", key)
		}
	}
	if err != nil || len(key) != 32 {
		return nil, s, errors.New("密钥文件缺失、权限不正确或无法使用")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, s, err
	}
	db.aead, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, s, err
	}
	for name, enc := range s.Vault {
		if _, e := db.decrypt(name, enc); e != nil || !plan.ValidKey(name) {
			return nil, s, errors.New("本机密钥与密文不匹配")
		}
	}
	if err := db.validateInbox(s); err != nil {
		return nil, s, err
	}
	ok = true
	return db, s, nil
}
func readKey(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("密钥文件权限不正确")
	}
	return io.ReadAll(io.LimitReader(f, 33))
}
func (db *store) encrypt(name, value string) string {
	data := db.aead.Seal(nil, nil, []byte(value), []byte(name))
	return base64.StdEncoding.EncodeToString(data)
}
func (db *store) decrypt(name, value string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", err
	}
	b, err := db.aead.Open(nil, nil, data, []byte(name))
	return string(b), err
}

func (db *store) save(s state) error {
	if db.sequence == 0 {
		if err := atomicWrite(db.path, journalName, nil); err != nil {
			return err
		}
	}
	s.Sequence = db.sequence + 1
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if len(b) > maxState {
		return errors.New("状态文件达到容量上限")
	}
	if err = atomicWrite(db.path, "state.json", b); err != nil {
		return err
	}
	db.sequence = s.Sequence
	// The checkpoint already includes all frames up to its sequence.
	// If rotation fails, stick to full snapshots until the next rotation.
	if !db.journalReady || db.journalBytes != 0 || db.frames != 0 {
		db.journalReady = atomicWrite(db.path, journalName, nil) == nil
		db.journalBytes = 0
		db.frames = 0
	}
	return nil
}

func atomicWrite(dir, name string, b []byte) error {
	f, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	// The rename is the commit point. A directory sync improves crash
	// durability where supported, but must not roll memory back after rename.
	if d, e := os.Open(dir); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
