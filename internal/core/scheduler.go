package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

// Each root event/run owns one visited set. It is only touched under mu.
type chain struct {
	root string
	seen map[string]bool
}
type job struct {
	id         string
	task       plan.Task
	vars       plan.Variables
	secrets    map[string]string
	ctx        context.Context
	cancel     context.CancelFunc
	flow       *chain
	depth      int
	stream     *stream
	progress   *run.Progress
	previous   string // copied on submission with the rest of the definition
	superseded bool   // written and read only under Engine.mu
}
type Dispatch struct {
	Matched int      `json:"matched"`
	Queued  int      `json:"queued"`
	Skipped int      `json:"skipped"`
	IDs     []string `json:"ids"`
}

// batch builds an atomic set of new run records. Workers see a job only
// after the enclosing state transaction (including its cursor) succeeds.
type batch struct {
	jobs []*job
	e    *Engine
	s    *state
}

func (b *batch) add(t plan.Task, source string, event plan.Event, values map[string]string, f *chain, parent string, depth int) (*job, error) {
	e := b.e
	if e.closing {
		return nil, ErrStopped
	}
	if e.fault {
		return nil, ErrStorage
	}
	if b.s.Paused {
		return nil, ErrPaused
	}
	if e.active[t.ID] != nil || f.seen[t.ID] {
		return nil, ErrBusy
	}
	if len(e.queue)+len(b.jobs) >= queueLimit || depth > 8 || len(f.seen) >= 64 {
		return nil, ErrFull
	}
	if err := e.ready(t); err != nil {
		return nil, err
	}
	if err := t.CheckOverrides(values); err != nil {
		return nil, err
	}
	keys := map[string]string{}
	for _, key := range t.SecretNames() {
		value, err := e.db.decrypt(key, b.s.Vault[key])
		if err != nil {
			return nil, errors.New("密钥不可用")
		}
		keys[key] = value
	}
	id := rand.Text()
	if f.root == "" {
		f.root = id
	}
	now := time.Now()
	vars := plan.Variables{TaskID: t.ID, RunID: id, Overrides: maps.Clone(values), Event: event, Time: now, Secrets: func(k string) (string, bool) { v, ok := keys[k]; return v, ok }}
	if _, err := t.Render(vars); err != nil {
		return nil, err
	}
	var cur *stream
	if t.Action.IsInbox() {
		var err error
		cur, err = e.db.readStream(*b.s, t.ID)
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	if cur != nil {
		ctx = run.WithValidators(ctx, cur.Validators)
	}
	var progress *run.Progress
	if t.Action.IsFile() {
		progress = &run.Progress{}
		ctx = run.WithProgress(ctx, progress)
	}
	j := &job{stream: cur, progress: progress, previous: b.s.LastSent[t.ID], task: t, id: id, vars: vars, secrets: keys, flow: f, depth: depth, ctx: ctx, cancel: cancel}
	rec := Record{ID: id, TaskID: t.ID, Name: t.Name, Type: t.Action.DisplayType(), Revision: t.Revision, Status: "queued", Source: source, EventName: event.Name, Queued: now, RootID: f.root, ParentID: parent}
	b.s.Runs = append([]Record{rec}, b.s.Runs...)
	b.jobs = append(b.jobs, j)
	f.seen[t.ID] = true
	return j, nil
}
func (b *batch) publish() {
	for _, j := range b.jobs {
		b.e.active[j.task.ID] = j
		b.e.queue = append(b.e.queue, j)
	}
	if len(b.jobs) > 0 {
		b.e.cond.Broadcast()
	}
}
func (b *batch) discard() {
	for _, j := range b.jobs {
		j.cancel()
		delete(j.flow.seen, j.task.ID)
	}
}
func (b *batch) submit() error {
	if err := b.e.persist(*b.s, true); err != nil {
		b.discard()
		return err
	}
	b.publish()
	return nil
}
func (b *batch) send(event plan.Event, f *chain, parent string, depth int) Dispatch {
	d := Dispatch{IDs: []string{}}
	for _, t := range b.s.Tasks {
		if !t.Enabled || t.Trigger.Type != "event" || t.Trigger.Event != event.Name {
			continue
		}
		d.Matched++
		j, err := b.add(t, "event", event, nil, f, parent, depth)
		if err != nil {
			d.Skipped++
			continue
		}
		d.Queued++
		d.IDs = append(d.IDs, j.id)
	}
	return d
}

func (e *Engine) Run(id string, revision int, values map[string]string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := index(e.state, id)
	if i < 0 {
		return "", ErrMissing
	}
	t := e.state.Tasks[i]
	if revision != t.Revision {
		return "", ErrConflict
	}
	s := e.state.clone()
	b := batch{s: &s, e: e}
	j, err := b.add(t, "manual", plan.Event{}, values, &chain{seen: map[string]bool{}}, "", 0)
	if err != nil {
		return "", err
	}
	if err = b.submit(); err != nil {
		return "", err
	}
	return j.id, nil
}
func (e *Engine) Fire(event plan.Event) (Dispatch, error) {
	if !plan.ValidEvent(event.Name) || len(event.Data) > 16384 {
		return Dispatch{}, errors.New("事件名无效或事件数据超过 16 KiB")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Paused {
		return Dispatch{}, ErrPaused
	}
	if e.fault {
		return Dispatch{}, ErrStorage
	}
	s := e.state.clone()
	b := batch{s: &s, e: e}
	d := b.send(event, &chain{root: rand.Text(), seen: map[string]bool{}}, "", 0)
	if d.Queued > 0 {
		if err := b.submit(); err != nil {
			return Dispatch{}, err
		}
	}
	return d, nil
}
func (e *Engine) Cancel(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, j := range e.active {
		if j.id != id {
			continue
		}
		j.cancel()
		if i := slices.Index(e.queue, j); i >= 0 {
			e.queue = slices.Delete(e.queue, i, i+1)
			e.complete(j, run.Result{}, "cancelled", context.Canceled)
		}
		return nil
	}
	return ErrMissing
}

func (e *Engine) loop() {
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	for {
		e.tick(time.Now())
		select {
		case <-timer.C:
		case <-e.stop:
			return
		}
	}
}
func (e *Engine) tick(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return
	}
	if e.fault {
		if err := e.db.save(e.state); err != nil {
			return
		}
		e.fault = false
	}
	if e.state.Paused || len(e.queue) >= queueLimit {
		return
	}
	var due []int
	for i, t := range e.state.Tasks {
		if t.Enabled && t.Next != nil && !t.Next.After(now) && e.ready(t) == nil {
			due = append(due, i)
		}
	}
	if len(due) == 0 {
		return
	}
	slices.SortStableFunc(due, func(a, b int) int { return e.state.Tasks[a].Next.Compare(*e.state.Tasks[b].Next) })
	s := e.state.clone()
	b := batch{s: &s, e: e}
	for _, i := range due {
		if len(e.queue)+len(b.jobs) >= queueLimit {
			break
		}
		task := s.Tasks[i]
		schedule, err := task.Trigger.Parse()
		if err != nil {
			continue
		}
		next, err := schedule.Advance(*task.Next, now)
		if err != nil {
			continue
		}
		_, err = b.add(task, "schedule", plan.Event{}, nil, &chain{seen: map[string]bool{}}, "", 0)
		if err != nil {
			rec := Record{ID: rand.Text(), TaskID: task.ID, Name: task.Name, Type: task.Action.DisplayType(), Revision: task.Revision, Source: "schedule", Status: "skipped", Queued: now, Ended: &now, Error: err.Error()}
			s.Runs = append([]Record{rec}, s.Runs...)
		}
		if next.IsZero() {
			s.Tasks[i].Next = nil
			s.Tasks[i].Enabled = false
			s.Tasks[i].Revision++
			s.Tasks[i].Updated = now
		} else {
			s.Tasks[i].Next = &next
		}
	}
	_ = b.submit() // a failed commit sets fault and leaves all cursors untouched
}
func (e *Engine) worker() {
	for {
		e.mu.Lock()
		j := e.nextJob()
		for j == nil {
			if e.closing && len(e.queue) == 0 {
				e.mu.Unlock()
				return
			}
			e.cond.Wait()
			j = e.nextJob()
		}
		e.mu.Unlock()
		v, status, err := e.execute(j)
		e.mu.Lock()
		e.running--
		if j.isDownload() {
			e.downloading--
		}
		e.complete(j, v, status, err)
		e.cond.Broadcast()
		e.mu.Unlock()
	}
}

func record(s state, id string) *Record {
	for i := range s.Runs {
		if s.Runs[i].ID == id {
			return &s.Runs[i]
		}
	}
	panic("active job missing from state")
}
func (e *Engine) progress(j *job, status string, attempt int, problem string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if j.ctx.Err() != nil {
		return j.ctx.Err()
	}
	if e.fault {
		return ErrStorage
	}
	s := e.state.clone()
	rec := record(s, j.id)
	if rec.Started == nil {
		now := time.Now()
		rec.Started = &now
	}
	rec.Status = status
	rec.Attempts = attempt
	rec.Error = problem
	return e.persist(s, true)
}
func (e *Engine) execute(j *job) (out run.Result, status string, err error) {
	defer func() {
		if recover() != nil {
			out = run.Result{}
			status = "failed"
			err = errors.New("执行器异常，已安全停止本次操作")
		}
	}()
	p := j.task.Policy
	action, err := j.task.Render(j.vars)
	if err != nil {
		return out, "failed", err
	}
	for attempt := 1; attempt <= p.Retries+1; attempt++ {
		if err = e.progress(j, "running", attempt, ""); err != nil {
			return out, "failed", err
		}
		ctx, cancel := context.WithTimeout(j.ctx, time.Duration(p.Timeout)*time.Second)
		out, err = func() (run.Result, error) {
			defer cancel()
			v, problem := e.runner.Do(ctx, action)
			if ctx.Err() != nil {
				return v, ctx.Err()
			}
			return v, problem
		}()
		if j.ctx.Err() != nil {
			return out, "cancelled", j.ctx.Err()
		}
		if err == nil {
			return out, "success", nil
		}
		status = "failed"
		if errors.Is(err, context.DeadlineExceeded) {
			status = "timeout"
		}
		if attempt > p.Retries {
			break
		}
		if problem := e.progress(j, "retrying", attempt, explain(err)); problem != nil {
			return out, "failed", problem
		}
		interval := min(3600, p.Backoff<<(attempt-1))
		select {
		case <-j.ctx.Done():
			return out, "cancelled", j.ctx.Err()
		case <-time.After(time.Duration(interval) * time.Second):
		}
	}
	return out, status, err
}
func explain(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "已取消执行"
	case errors.Is(err, context.DeadlineExceeded):
		return "执行超时"
	default:
		return run.Clip(err.Error(), 512)
	}
}

// Compare the selected text, not the whole response. No raw event data goes
// into the journal. Advance the marker only once someone accepted the event,
// in the same transaction that creates the child records.
func (b *batch) dispatchResult(j *job, ev plan.Event, compare bool) string {
	var digest string
	if compare {
		digest = fmt.Sprintf("%x", sha256.Sum256([]byte(ev.Data)))
		if j.previous == digest {
			return ev.Name + " 数据未变化，未重复发送"
		}
	}
	d := b.send(ev, j.flow, j.id, j.depth+1)
	if compare && d.Queued > 0 && !j.superseded {
		if b.s.LastSent == nil {
			b.s.LastSent = make(map[string]string)
		}
		b.s.LastSent[j.task.ID] = digest
	}
	return fmt.Sprintf("%s 已提交 %d，跳过 %d", ev.Name, d.Queued, d.Skipped)
}

// complete runs with mu held. Downstream jobs and the parent result are
// committed together. On disk failure retain the terminal result in memory,
// discard new work and block dispatch until storage recovers.
func (e *Engine) complete(j *job, v run.Result, status string, err error) {
	if j.ctx.Err() != nil {
		status = "cancelled"
		err = context.Canceled
	}
	j.cancel()
	delete(e.active, j.task.ID)
	if r := j.task.Action.Output; r != nil && r.Resume {
		if run.HasCheckpoint(filepath.Join(e.db.path, "downloads"), j.task.ID) {
			e.checkpoints[j.task.ID] = true
			if status != "success" {
				v.Summary = "保留续传缓存，下次运行将复核可用分片"
			}
		} else {
			delete(e.checkpoints, j.task.ID)
		}
	}
	event := v.Event
	payload := v.Payload
	v.Event = nil
	v.Payload = ""
	if len(j.secrets) > 0 && v.Output != "" {
		v.Output = "（本次使用了密钥，已隐藏输出）"
	}
	v.Output = run.Clip(v.Output, 8192)
	now := time.Now()
	s := e.state.clone()
	poll := v.Poll
	v.Poll = nil
	notify := true
	if j.task.Action.IsInbox() {
		if status == "success" {
			payload, notify = e.db.applyPoll(&s, j, poll, &v, now)
		} else {
			v.Subscription = nil
		}
	}
	// Retain a just-finished long-running job even when hundreds of other
	// jobs completed between submission and completion.
	pos := slices.IndexFunc(s.Runs, func(rec Record) bool { return rec.ID == j.id })
	current := s.Runs[pos]
	copy(s.Runs[1:pos+1], s.Runs[:pos])
	s.Runs[0] = current
	r := &s.Runs[0]
	r.Status = status
	r.Ended = &now
	r.Error = explain(err)
	r.Result = v
	b := batch{s: &s, e: e}
	if !e.closing && !e.fault && !s.Paused && status != "cancelled" {
		events := []plan.Event{}
		p := j.task.Policy
		if status == "success" {
			if event != nil {
				events = append(events, *event)
			}
			if p.SuccessEvent != "" && notify {
				data := j.id
				switch p.SuccessData {
				case "json", "count", "first_title", "first_link", "first_attachment", "items":
					data = payload
				case "http_status":
					data = fmt.Sprint(v.HTTPStatus)
				case "file":
					data = v.File
					if j.task.Action.Destination() == "file" {
						data = "downloads/" + v.File
					}
				case "sha256":
					data = v.SHA256
				}
				events = append(events, plan.Event{Name: p.SuccessEvent, Data: data})
			}
		} else if p.FailureEvent != "" {
			events = append(events, plan.Event{Name: p.FailureEvent, Data: j.id})
		}
		for _, ev := range events {
			desc := b.dispatchResult(j, ev, status == "success" && p.OnlyOnChange)
			rec := record(s, j.id)
			rec.Result.Summary = strings.TrimPrefix(rec.Result.Summary+" · "+desc, " · ")
		}
	}
	s.trim()
	if saveErr := e.execution(s); saveErr != nil {
		b.discard()
		e.fault = true
		fallback := e.state.clone()
		end := record(fallback, j.id)
		*end = *record(s, j.id)
		end.Result.Summary = v.Summary
		if j.task.Action.IsInbox() && status == "success" {
			end.Status = "failed"
			end.Error = ErrStorage.Error()
			end.Result.Subscription = nil
			end.Result.Summary = "收件箱和订阅进度未提交"
		}
		if len(b.jobs) > 0 {
			end.Error += " 事件未提交，存储故障"
		}
		fallback.trim()
		e.state = fallback
		return
	}
	e.state = s
	e.fault = false
	b.publish()
}
