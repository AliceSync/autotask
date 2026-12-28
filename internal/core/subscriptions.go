package core

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"autotask/internal/entries"
	"autotask/internal/run"
)

const (
	maxInbox   = 500
	maxSeen    = 768
	maxPayload = 16 << 10
)

var errInbox = errors.New("无法校验订阅数据，已保留原件")

type stream struct {
	Seen       []string       `json:"seen"`
	Validators run.Validators `json:"validators"`
	Format     string         `json:"format"`
}

type storedItem struct {
	ID      string    `json:"id"`
	TaskID  string    `json:"taskId"`
	Name    string    `json:"name"`
	RunID   string    `json:"runId"`
	At      time.Time `json:"at"`
	Read    bool      `json:"read"`
	Content string    `json:"content"`
}

func (v storedItem) label() string { return "item:" + v.TaskID + ":" + v.RunID + ":" + v.ID }

func (db *store) readStream(s state, id string) (*stream, error) {
	value, ok := s.Streams[id]
	if !ok {
		return nil, nil
	}
	text, err := db.decrypt("stream:"+id, value)
	var cur stream
	if err != nil || json.Unmarshal([]byte(text), &cur) != nil || len(cur.Seen) > maxSeen || len(cur.Validators.Source) != 64 || cur.Format == "" {
		return nil, errInbox
	}
	for _, k := range cur.Seen {
		if len(k) != 22 {
			return nil, errInbox
		}
	}
	return &cur, nil
}

func (db *store) readItem(v storedItem) (entries.Item, error) {
	text, err := db.decrypt(v.label(), v.Content)
	var it entries.Item
	if err != nil || json.Unmarshal([]byte(text), &it) != nil || it.Title == "" {
		return it, errInbox
	}
	return it, nil
}

func (db *store) validateInbox(s state) error {
	if len(s.Inbox) > maxInbox || len(s.Streams) > len(s.Tasks) {
		return errInbox
	}
	for id := range s.Streams {
		i := index(s, id)
		if i < 0 || !s.Tasks[i].Action.IsInbox() {
			return errInbox
		}
		if _, err := db.readStream(s, id); err != nil {
			return err
		}
	}
	ids := make(map[string]bool, len(s.Inbox))
	for _, it := range s.Inbox {
		if it.ID == "" || it.TaskID == "" || it.RunID == "" || it.At.IsZero() || ids[it.ID] {
			return errInbox
		}
		if _, err := db.readItem(it); err != nil {
			return err
		}
		ids[it.ID] = true
	}
	return nil
}

// No user-controlled value is interpolated into JSON. Compact, unescaped
// storage keeps the quota independent of the number of ampersands in URLs.
func encodeJSON(value any) string {
	var buf bytes.Buffer
	w := json.NewEncoder(&buf)
	w.SetEscapeHTML(false)
	if err := w.Encode(value); err != nil {
		panic("invalid internal representation")
	}
	return buf.String()[:buf.Len()-1]
}

// Always return a complete JSON object. A large batch is truncated at an
// item boundary so subscribers can check total and truncated.
func itemsPayload(items []entries.Item) string {
	prefix := fmt.Sprintf(`{"total":%d,"items":[`, len(items))
	var b bytes.Buffer
	b.WriteString(prefix)
	n := 0
	for _, item := range items {
		text := encodeJSON(item)
		if b.Len()+len(text)+32 > maxPayload {
			break
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteString(text)
		n++
	}
	fmt.Fprintf(&b, `],"truncated":%t}`, n < len(items))
	return b.String()
}

// applyPoll runs under the scheduler lock after cancellation is checked.
// Only the pending transaction is mutated. The cursor, arrivals and any
// downstream submissions share the same journal frame.
func (db *store) applyPoll(s *state, j *job, poll *run.Poll, v *run.Result, at time.Time) (string, bool) {
	cur := j.stream
	if j.superseded {
		v.Summary = "订阅配置已更改，已丢弃旧请求结果"
		v.Subscription = nil
		return "", false
	}
	if poll == nil {
		if v.Subscription != nil && v.Subscription.Unchanged && cur != nil {
			v.Subscription.Format = cur.Format
		}
		return "", false
	}
	out := j.task.Action.Output
	base := cur == nil && out.Baseline
	stats := &run.EntryStats{Format: poll.Format, Total: poll.Total, Matched: poll.Matched, Duplicates: poll.Duplicates, Baseline: base}
	v.Subscription = stats
	old := make(map[string]bool)
	if cur != nil {
		for _, key := range cur.Seen {
			old[key] = true
		}
	}
	next := stream{Validators: poll.Validators, Format: poll.Format}
	// Remember the entire first page even if only its first N rows are
	// requested. Reordering must not re-import the remainder next time.
	current := make(map[string]bool)
	var added []entries.Item
	var arrivals []storedItem
	for _, it := range poll.Items {
		if current[it.Key] {
			continue
		}
		current[it.Key] = true
		next.Seen = append(next.Seen, it.Key)
		if base || old[it.Key] || cur == nil && len(added) >= out.FirstLimit {
			continue
		}
		row := storedItem{ID: rand.Text(), TaskID: j.task.ID, Name: j.task.Name, RunID: j.id, At: at}
		row.Content = db.encrypt(row.label(), encodeJSON(it))
		added = append(added, it)
		arrivals = append(arrivals, row)
	}
	if cur != nil {
		for _, key := range cur.Seen {
			if len(next.Seen) >= maxSeen {
				break
			}
			if !current[key] {
				next.Seen = append(next.Seen, key)
			}
		}
	}
	if cur == nil || cur.Format != next.Format || cur.Validators != next.Validators || !slices.Equal(cur.Seen, next.Seen) {
		if s.Streams == nil {
			s.Streams = make(map[string]string)
		}
		s.Streams[j.task.ID] = db.encrypt("stream:"+j.task.ID, encodeJSON(next))
	}
	stats.Added = len(added)
	v.Summary = fmt.Sprintf("%s · 匹配 %d/%d · 新增 %d 条", stats.Format, stats.Matched, stats.Total, stats.Added)
	if base {
		v.Summary += " · 已建立基准"
	}
	if len(added) == 0 {
		return "", false
	}
	s.Inbox = append(arrivals, s.Inbox...)
	s.InboxRevision++
	switch j.task.Policy.SuccessData {
	case "count":
		return fmt.Sprint(len(added)), true
	case "items":
		return itemsPayload(added), true
	case "first_title":
		return added[0].Title, true
	case "first_attachment":
		if added[0].Attachment == "" {
			v.Summary += " · 首条没有附件，未发送事件"
			return "", false
		}
		return added[0].Attachment, true
	case "first_link":
		if added[0].URL == "" {
			v.Summary += " · 首条没有链接，未发送事件"
			return "", false
		}
		return added[0].URL, true
	default:
		return j.id, true
	}
}
