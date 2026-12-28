package core

import (
	"autotask/internal/plan"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestJournalRecovery(t *testing.T) {
	path := dir(t)
	db, s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	next := now.Add(time.Second)
	s.Tasks = append(s.Tasks, plan.Task{ID: "one", Revision: 1, Created: now, Updated: now, Next: &next, Spec: plan.Spec{Name: "job", Enabled: true, Trigger: plan.Trigger{Type: "interval", Every: 1}, Action: plan.Action{Type: "event", Event: &plan.Event{Name: "local"}}}})
	for i := range maxHistory {
		s.Runs = append(s.Runs, Record{ID: fmt.Sprint(i), TaskID: "one", Source: "schedule", Queued: now, Ended: &now, Status: "success"})
	}
	if err = db.save(s); err != nil {
		t.Fatal(err)
	}
	size, _ := os.Stat(filepath.Join(path, "state.json"))
	changes := func(fn func(*state)) {
		t.Helper()
		before := s.clone()
		fn(&s)
		s.trim()
		if err = db.execution(before, s); err != nil {
			t.Fatal(err)
		}
	}
	changes(func(s *state) {
		n := next.Add(time.Second)
		s.Tasks[0].Next = &n
		s.Runs = append([]Record{{ID: "work", Status: "queued", TaskID: "one", Queued: now}, {ID: "other", Status: "queued", TaskID: "one", Queued: now}}, s.Runs...)
	})
	changes(func(s *state) {
		r := record(*s, "work")
		r.Status = "running"
		r.Started = &now
		r.Attempts = 1
	})
	changes(func(s *state) {
		s.Runs[1].Status = "success"
		s.Runs[1].Ended = &now
		s.Runs[0], s.Runs[1] = s.Runs[1], s.Runs[0]
	})
	jpath := filepath.Join(path, journalName)
	data, err := os.ReadFile(jpath)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) > size.Size()/8 {
		t.Fatal("the journal rewrote unchanged history")
	}
	t.Logf("snapshot=%d B, three transitions incl. two admissions=%d B", size.Size(), len(data))
	if err = os.WriteFile(jpath, append(data, []byte("uncommitted tail")...), 0600); err != nil {
		t.Fatal(err)
	}
	db.lock.Close()
	db2, got, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Sequence = got.Sequence
	expected, _ := json.Marshal(s)
	actual, _ := json.Marshal(got)
	if !bytes.Equal(actual, expected) {
		t.Fatal("replay did not restore exact cursor and history order")
	}
	if err = db2.save(got); err != nil {
		t.Fatal(err)
	}
	db2.lock.Close()
	// Crash after the new snapshot renamed, before old frames rotated.
	if err = os.WriteFile(jpath, data, 0600); err != nil {
		t.Fatal(err)
	}
	db3, got, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != maxHistory+1 || got.Runs[0].ID != "other" || got.Runs[1].ID != "work" {
		t.Error("replayed compacted frames")
	}
	db3.lock.Close()
	data[0] ^= 1
	if err = os.WriteFile(jpath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if invalid, _, err := openStore(path); err == nil {
		invalid.lock.Close()
		t.Fatal("corrupt record accepted")
	}
}
func TestJournalRefusesBrokenSequence(t *testing.T) {
	s := state{Sequence: 9}
	if (delta{Sequence: 11}).apply(&s) == nil {
		t.Fatal("missing frame accepted")
	}
	if (delta{Sequence: 10, Changes: []runChange{{Index: 1, Record: Record{ID: "bad"}}}}).apply(&s) == nil {
		t.Fatal("invalid position accepted")
	}
}
func TestJournalRollAndInterruptedExecution(t *testing.T) {
	path := dir(t)
	db, s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.save(s); err != nil {
		t.Fatal(err)
	}
	db.frames = maxFrames
	before := s.clone()
	s.Runs = append(s.Runs, Record{ID: "old", Status: "queued", Queued: time.Now()})
	if err = db.execution(before, s); err != nil || db.frames != 0 {
		t.Fatal("rotation failed", err)
	}
	before = s.clone()
	s.Runs[0].Status = "running"
	if err = db.execution(before, s); err != nil {
		t.Fatal(err)
	}
	db.lock.Close()
	e, err := Open(path, Options{Limits: Limits{Workers: 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, err := e.Record("old")
	if err != nil || r.Status != "interrupted" {
		t.Error("outstanding work replayed", r, err)
	}
}
