package core

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"autotask/internal/entries"
)

const pageSize = 20

type InboxStats struct {
	Total    int    `json:"total"`
	Unread   int    `json:"unread"`
	Revision uint64 `json:"revision"`
	Limit    int    `json:"limit"`
}

type InboxItem struct {
	ID     string    `json:"id"`
	TaskID string    `json:"taskId"`
	Name   string    `json:"name"`
	RunID  string    `json:"runId"`
	At     time.Time `json:"at"`
	Read   bool      `json:"read"`
	entries.Item
}

type InboxSource struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Unread int    `json:"unread"`
	Active bool   `json:"active"`
}

type InboxPage struct {
	InboxStats
	Matched  int           `json:"matched"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
	Items    []InboxItem   `json:"items"`
	Sources  []InboxSource `json:"sources"`
}

func inboxStats(s state) (InboxStats, map[string]int) {
	bySource := map[string]int{}
	stats := InboxStats{Total: len(s.Inbox), Revision: s.InboxRevision, Limit: maxInbox}
	for _, v := range s.Inbox {
		if !v.Read {
			bySource[v.TaskID]++
			stats.Unread++
		}
	}
	return stats, bySource
}

func (e *Engine) Inbox(task, q string, unread bool, page int) (InboxPage, error) {
	if len(task) > 64 || len(q) > 512 || page < 1 || page > maxInbox/pageSize {
		return InboxPage{}, errors.New("订阅来源、搜索内容或页码不正确")
	}
	q = strings.ToLower(strings.TrimSpace(q))
	// The published state is immutable. Searching/decryption can run
	// without holding up scheduler workers.
	e.mu.Lock()
	s := e.state
	e.mu.Unlock()
	stats, counts := inboxStats(s)
	view := InboxPage{InboxStats: stats, Items: []InboxItem{}, Sources: []InboxSource{}, PageSize: pageSize}
	sources := map[string]InboxSource{}
	for _, t := range s.Tasks {
		if t.Action.IsInbox() {
			sources[t.ID] = InboxSource{t.ID, t.Name, counts[t.ID], true}
		}
	}
	for _, v := range s.Inbox {
		if _, ok := sources[v.TaskID]; !ok {
			sources[v.TaskID] = InboxSource{v.TaskID, v.Name, counts[v.TaskID], false}
		}
		if unread && v.Read || task != "" && v.TaskID != task {
			continue
		}
		item, err := e.db.readItem(v)
		if err != nil {
			return InboxPage{}, err
		}
		name := sources[v.TaskID].Name
		if q != "" && !strings.Contains(strings.ToLower(name+"\n"+item.Title+"\n"+item.Summary+"\n"+item.URL+"\n"+item.Attachment), q) {
			continue
		}
		view.Items = append(view.Items, InboxItem{v.ID, v.TaskID, name, v.RunID, v.At, v.Read, item})
	}
	for _, source := range sources {
		view.Sources = append(view.Sources, source)
	}
	slices.SortFunc(view.Sources, func(a, b InboxSource) int {
		if n := cmp.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	view.Matched = len(view.Items)
	view.Page = min(page, max(1, (view.Matched+pageSize-1)/pageSize))
	start := (view.Page - 1) * pageSize
	view.Items = view.Items[start:min(start+pageSize, view.Matched)]
	return view, nil
}

// Limit mutations to explicit item IDs. New arrivals cannot be marked or
// removed accidentally between opening a page and submitting a change.
func (e *Engine) UpdateInbox(ids []string, read *bool, remove bool) error {
	if len(ids) == 0 || len(ids) > pageSize || (read != nil) == remove {
		return errors.New("请选择 1–20 条记录和一个操作")
	}
	pick := map[string]bool{}
	for _, id := range ids {
		if id == "" || len(id) > 64 || pick[id] {
			return errors.New("条目标识不正确或重复")
		}
		pick[id] = true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state.clone()
	found := 0
	changed := false
	for i, v := range s.Inbox {
		if !pick[v.ID] {
			continue
		}
		found++
		if read != nil && v.Read != *read {
			s.Inbox[i].Read = *read
			changed = true
		}
	}
	if found != len(ids) {
		return ErrMissing
	}
	if remove {
		s.Inbox = slices.DeleteFunc(s.Inbox, func(v storedItem) bool { return pick[v.ID] })
		changed = true
	}
	if !changed {
		return nil
	}
	s.InboxRevision++
	return e.commit(s)
}
