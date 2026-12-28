package core

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

const (
	journalName = "execution.journal"
	maxJournal  = 4 << 20
	maxFrames   = 2048
)

var errJournal = errors.New("执行日志校验失败，已停止并保留原件")

type cursorChange struct {
	ID       string     `json:"id"`
	Revision int        `json:"revision"`
	Enabled  bool       `json:"enabled"`
	Updated  time.Time  `json:"updated"`
	Next     *time.Time `json:"next"`
}
type runChange struct {
	Index  int    `json:"index"`
	Record Record `json:"record"`
}
type delta struct {
	Sequence      uint64            `json:"seq"`
	Cursors       []cursorChange    `json:"cursors,omitempty"`
	Changes       []runChange       `json:"runs,omitempty"`
	Streams       map[string]string `json:"streams,omitempty"`
	Arrivals      []storedItem      `json:"arrivals,omitempty"`
	InboxRevision uint64            `json:"inboxRevision,omitempty"`
	Sent          map[string]string `json:"sent,omitempty"`
}

// Execution transactions advance cursors, dispatch markers and run state.
// Configuration, secret and pause changes always take a full checkpoint.
func diff(from, to state, seq uint64) delta {
	d := delta{Sequence: seq}
	for i, t := range to.Tasks {
		a := from.Tasks[i]
		if a.Next != t.Next || a.Enabled != t.Enabled || a.Revision != t.Revision || a.Updated != t.Updated {
			d.Cursors = append(d.Cursors, cursorChange{t.ID, t.Revision, t.Enabled, t.Updated, t.Next})
		}
	}
	// Deletions only happen on configuration changes (full snapshots).
	for id, value := range to.LastSent {
		if from.LastSent[id] != value {
			if d.Sent == nil {
				d.Sent = make(map[string]string)
			}
			d.Sent[id] = value
		}
	}
	for id, value := range to.Streams {
		if from.Streams[id] != value {
			if d.Streams == nil {
				d.Streams = make(map[string]string)
			}
			d.Streams[id] = value
		}
	}
	if to.InboxRevision != from.InboxRevision {
		d.InboxRevision = to.InboxRevision
		for _, item := range to.Inbox {
			if len(from.Inbox) > 0 && item.ID == from.Inbox[0].ID {
				break
			}
			d.Arrivals = append(d.Arrivals, item)
		}
	}
	old := make(map[string]int, len(from.Runs))
	for i, r := range from.Runs {
		old[r.ID] = i
	}
	for i, r := range to.Runs {
		if pos, ok := old[r.ID]; !ok || from.Runs[pos] != r {
			d.Changes = append(d.Changes, runChange{i, r})
		}
	}
	return d
}

func (d delta) apply(s *state) error {
	if d.Sequence != s.Sequence+1 {
		return errJournal
	}
	for _, v := range d.Cursors {
		pos := index(*s, v.ID)
		if pos < 0 {
			return errJournal
		}
		t := &s.Tasks[pos]
		t.Next, t.Enabled, t.Revision, t.Updated = v.Next, v.Enabled, v.Revision, v.Updated
	}
	for id, value := range d.Sent {
		if s.LastSent == nil {
			s.LastSent = make(map[string]string)
		}
		s.LastSent[id] = value
	}
	for id, value := range d.Streams {
		if s.Streams == nil {
			s.Streams = make(map[string]string)
		}
		s.Streams[id] = value
	}
	if len(d.Arrivals) > 0 || d.InboxRevision != 0 {
		if len(d.Arrivals) < 1 || len(d.Arrivals) > maxInbox || d.InboxRevision != s.InboxRevision+1 {
			return errJournal
		}
		s.Inbox = append(slices.Clone(d.Arrivals), s.Inbox...)
		s.InboxRevision = d.InboxRevision
	}
	changed := make(map[string]bool, len(d.Changes))
	for _, v := range d.Changes {
		if v.Record.ID == "" || changed[v.Record.ID] {
			return errJournal
		}
		changed[v.Record.ID] = true
	}
	s.Runs = slices.DeleteFunc(s.Runs, func(r Record) bool { return changed[r.ID] })
	last := -1
	for _, v := range d.Changes {
		if v.Index <= last || v.Index > len(s.Runs) {
			return errJournal
		}
		s.Runs = slices.Insert(s.Runs, v.Index, v.Record)
		last = v.Index
	}
	s.trim()
	s.Sequence = d.Sequence
	return nil
}

func (db *store) execution(from, to state) error {
	if !db.journalReady || db.frames >= maxFrames {
		return db.save(to)
	}
	d := diff(from, to, db.sequence+1)
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	frame := fmt.Appendf(nil, "%x ", sha256.Sum256(data))
	frame = append(frame, data...)
	frame = append(frame, '\n')
	if db.journalBytes+int64(len(frame)) > maxJournal {
		return db.save(to)
	}
	f, err := os.OpenFile(filepath.Join(db.path, journalName), os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != db.journalBytes {
		return errJournal
	}
	if _, err = f.Write(frame); err == nil {
		err = f.Sync()
	}
	if err != nil {
		db.journalReady = false
		_ = f.Truncate(db.journalBytes)
		_ = f.Sync()
		return err
	}
	db.frames++
	db.journalBytes += int64(len(frame))
	db.sequence++
	return nil
}

func (db *store) recoverJournal(s *state) error {
	db.sequence = s.Sequence
	f, err := os.OpenFile(filepath.Join(db.path, journalName), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) && s.Sequence == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxJournal {
		return errJournal
	}
	// After the snapshot rename, the previous journal may still be present.
	// Ignore only its committed prefix; enforce ordering in the new suffix.
	checkpoint := s.Sequence
	reader := bufio.NewReader(f)
	for {
		line, e := reader.ReadBytes('\n')
		if errors.Is(e, io.EOF) {
			break
		} // incomplete last append was never committed
		if e != nil {
			return e
		}
		sum, payload, found := bytes.Cut(line[:len(line)-1], []byte{' '})
		if !found || string(sum) != fmt.Sprintf("%x", sha256.Sum256(payload)) {
			return errJournal
		}
		var d delta
		if err = json.Unmarshal(payload, &d); err != nil || d.Sequence == 0 {
			return errJournal
		}
		if d.Sequence <= checkpoint {
			continue
		}
		if err = d.apply(s); err != nil {
			return err
		}
		db.sequence = s.Sequence
	}
	return nil
}
