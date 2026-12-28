package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

var (
	ErrMissing  = errors.New("未找到该记录")
	ErrConflict = errors.New("配置已被修改，请重新载入再编辑")
	ErrBusy     = errors.New("该任务正在运行或排队")
	ErrFull     = errors.New("执行队列已满")
	ErrPaused   = errors.New("调度器已暂停，请先恢复")
	ErrStopped  = errors.New("服务正在停止")
	ErrStorage  = errors.New("保存状态失败，已暂停接收新运行，请检查磁盘空间及权限")
)

const queueLimit = 64

type Record struct {
	ID        string     `json:"id"`
	TaskID    string     `json:"taskId"`
	Name      string     `json:"name"`
	Type      string     `json:"type"`
	Revision  int        `json:"revision"`
	Source    string     `json:"source"`
	EventName string     `json:"eventName,omitempty"`
	ParentID  string     `json:"parentId,omitempty"`
	RootID    string     `json:"rootId,omitempty"`
	Status    string     `json:"status"`
	Queued    time.Time  `json:"queued"`
	Started   *time.Time `json:"started,omitempty"`
	Ended     *time.Time `json:"ended,omitempty"`
	Attempts  int        `json:"attempts"`
	Error     string     `json:"error,omitempty"`
	Result    run.Result `json:"result"`
}

type TaskItem struct {
	ID          string       `json:"id"`
	Revision    int          `json:"revision"`
	Name        string       `json:"name"`
	Notes       string       `json:"notes,omitempty"`
	Type        string       `json:"type"`
	Enabled     bool         `json:"enabled"`
	Trigger     plan.Trigger `json:"trigger"`
	Next        *time.Time   `json:"next,omitempty"`
	Updated     time.Time    `json:"updated"`
	Blocked     string       `json:"blocked,omitempty"`
	Unread      int          `json:"unread,omitempty"`
	Checkpoint  bool         `json:"checkpoint,omitempty"`
	Destination string       `json:"destination,omitempty"`
}
type Snapshot struct {
	Tasks        []TaskItem        `json:"tasks"`
	Runs         []Record          `json:"runs"`
	Secrets      []string          `json:"secrets"`
	Capabilities plan.Capabilities `json:"capabilities"`
	Workers      int               `json:"workers"`
	Limits       Limits            `json:"limits"`
	Running      int               `json:"running"`
	Downloading  int               `json:"downloading"`
	Connections  int               `json:"connections"`
	Paused       bool              `json:"paused"`
	Fault        bool              `json:"fault"`
	Now          time.Time         `json:"now"`
	Started      time.Time         `json:"started"`
	Directory    string            `json:"directory"`
	Inbox        InboxStats        `json:"inbox"`
	HistoryLimit int               `json:"historyLimit"`
}

type executor interface {
	Do(context.Context, plan.Action) (run.Result, error)
	Capabilities() plan.Capabilities
}
type Engine struct {
	verifying            atomic.Bool
	checkpoints          map[string]bool
	mu                   sync.Mutex
	cond                 *sync.Cond
	group                sync.WaitGroup
	stop                 chan struct{}
	closing              bool
	fault                bool
	start                time.Time
	limits               Limits
	running, downloading int
	pool                 *run.DownloadPool
	runner               executor
	db                   *store
	state                state
	active               map[string]*job
	queue                []*job
}

func Open(dir string, workers int, exec, private bool) (*Engine, error) {
	if workers < 1 || workers > 16 {
		return nil, errors.New("并发数应为 1–16")
	}
	return OpenWithLimits(dir, Limits{Workers: workers}, exec, private)
}

func newEngine(dir string, workers int, runner executor) (*Engine, error) {
	if workers < 1 || workers > 16 {
		return nil, errors.New("并发数应为 1–16")
	}
	return startEngine(dir, Limits{Workers: workers}, runner)
}
func startEngine(dir string, override Limits, runner executor) (*Engine, error) {
	if _, err := chooseLimits(nil, override); err != nil {
		return nil, err
	}
	db, s, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	limits, err := chooseLimits(s.Limits, override)
	if err != nil {
		db.lock.Close()
		return nil, err
	}
	pool := run.NewDownloadPool(limits.Connections)
	if local, ok := runner.(run.Runner); ok {
		local.Pool = pool
		runner = local
	}
	if err = validateState(s); err != nil {
		db.lock.Close()
		return nil, err
	}
	s.Version = schemaVersion
	now := time.Now()
	for i := range s.Runs {
		r := &s.Runs[i]
		if r.Ended == nil {
			r.Status = "interrupted"
			r.Ended = &now
			r.Error = "上次进程中断，未自动重放"
		}
	}
	s.trim()
	if err = db.save(s); err != nil {
		db.lock.Close()
		return nil, err
	}
	e := &Engine{state: s, runner: runner, db: db, active: map[string]*job{}, limits: limits, pool: pool, stop: make(chan struct{}), start: now}
	e.checkpoints = make(map[string]bool)
	for _, t := range s.Tasks {
		if run.HasCheckpoint(filepath.Join(dir, "downloads"), t.ID) {
			e.checkpoints[t.ID] = true
		}
	}
	e.cond = sync.NewCond(&e.mu)
	e.group.Go(e.loop)
	for range 16 {
		e.group.Go(e.worker)
	}
	return e, nil
}

func validateState(s state) error {
	bad := errors.New("任务状态不完整，已停止以保护原始文件")
	if len(s.Tasks) > maxTasks || len(s.Vault) > 128 || len(s.LastSent) > len(s.Tasks) {
		return bad
	}
	seen := map[string]bool{}
	for _, task := range s.Tasks {
		if task.Revision < 1 || task.ID == "" || seen[task.ID] || task.Spec.Validate() != nil {
			return bad
		}
		timed := task.Enabled && task.Trigger.Type != "event"
		if (task.Next != nil) != timed {
			return bad
		}
		seen[task.ID] = true
	}
	for id, digest := range s.LastSent {
		i := index(s, id)
		if i < 0 || !s.Tasks[i].Policy.OnlyOnChange || len(digest) != 64 || strings.ToLower(digest) != digest {
			return bad
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return bad
		}
	}
	return nil
}
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil
	}
	e.closing = true
	close(e.stop)
	for _, j := range e.active {
		j.cancel()
	}
	e.cond.Broadcast()
	e.mu.Unlock()
	e.group.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.db.lock.Close()
	if e.fault || e.db.frames > 0 {
		return e.db.save(e.state)
	}
	return nil
}

func (e *Engine) commit(s state) error { return e.persist(s, false) }
func (e *Engine) execution(s state) error {
	if e.fault {
		return e.db.save(s)
	}
	return e.db.execution(e.state, s)
}
func (e *Engine) persist(s state, execution bool) error {
	if e.closing {
		return ErrStopped
	}
	s.trim()
	persist := e.db.save
	if execution {
		persist = e.execution
	}
	if err := persist(s); err != nil {
		e.fault = true
		return ErrStorage
	}
	e.state = s
	e.fault = false
	return nil
}

func (e *Engine) ready(t plan.Task) error {
	if err := t.Ready(e.runner.Capabilities(), func(key string) bool { _, ok := e.state.Vault[key]; return ok }); err != nil {
		return err
	}
	if r := t.Action.Request; r != nil {
		return run.CheckHost(r.URL, e.runner.Capabilities().Private)
	}
	return nil
}
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	view := Snapshot{
		Tasks: []TaskItem{}, Runs: slices.Clone(e.state.Runs), Secrets: slices.Sorted(maps.Keys(e.state.Vault)),
		Capabilities: e.runner.Capabilities(), Workers: e.limits.Workers, Limits: e.limits, Running: e.running, Downloading: e.downloading, Connections: e.pool.Used(), Paused: e.state.Paused, Fault: e.fault,
		Now: time.Now(), Started: e.start, Directory: e.db.path, HistoryLimit: maxHistory,
	}
	if view.Secrets == nil {
		view.Secrets = []string{}
	}
	var unread map[string]int
	view.Inbox, unread = inboxStats(e.state)
	for _, t := range e.state.Tasks {
		item := TaskItem{Unread: unread[t.ID], Checkpoint: e.checkpoints[t.ID], ID: t.ID, Revision: t.Revision, Name: t.Name, Notes: t.Notes, Type: t.Action.DisplayType(), Destination: t.Action.Destination(), Enabled: t.Enabled, Trigger: t.Trigger, Next: t.Next, Updated: t.Updated}
		if err := e.ready(t); err != nil {
			item.Blocked = err.Error()
		}
		view.Tasks = append(view.Tasks, item)
	}
	for i := range view.Runs {
		view.Runs[i] = e.liveRecord(view.Runs[i])
		v := &view.Runs[i]
		v.Result.Output = ""
		v.Result.Event = nil
	}
	return view
}
func index(s state, id string) int {
	return slices.IndexFunc(s.Tasks, func(t plan.Task) bool { return t.ID == id })
}
func (e *Engine) Task(id string) (plan.Task, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := index(e.state, id)
	if i < 0 {
		return plan.Task{}, ErrMissing
	}
	return taskCopy(e.state.Tasks[i]), nil
}
func (e *Engine) Record(id string) (Record, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.state.Runs {
		if r.ID == id {
			return e.liveRecord(r), nil
		}
	}
	return Record{}, ErrMissing
}

// Verification uses the recorded size and digest and never holds the
// scheduler lock while reading the stored file.
func (e *Engine) Verify(ctx context.Context, id string) error {
	rec, err := e.Record(id)
	if err != nil {
		return err
	}
	if rec.Status != "success" || rec.Result.File == "" {
		return errors.New("该记录没有可复验的成功文件")
	}
	if !e.verifying.CompareAndSwap(false, true) {
		return errors.New("已有文件正在校验，请稍后再试")
	}
	defer e.verifying.Store(false)
	return run.VerifyStored(ctx, e.db.path, rec.Type, rec.TaskID, rec.ID, rec.Result)
}

func taskCopy(t plan.Task) plan.Task {
	t.Spec = t.Spec.Clone()
	if t.Next != nil {
		val := *t.Next
		t.Next = &val
	}
	return t
}

func (e *Engine) Save(id string, revision int, spec plan.Spec) (plan.Task, error) {
	spec = spec.Clone()
	spec.Defaults()
	if err := spec.Validate(); err != nil {
		return plan.Task{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.saveLocked(id, revision, spec)
}
func (e *Engine) saveLocked(id string, revision int, spec plan.Spec) (plan.Task, error) {
	now := time.Now()
	task := plan.Task{Spec: spec, ID: id, Revision: revision + 1, Created: now, Updated: now}
	s := e.state.clone()
	i := index(s, id)
	var keepNext, keepMarker, keepStream bool
	if id == "" {
		if len(s.Tasks) >= maxTasks {
			return plan.Task{}, errors.New("任务已达 250 项上限")
		}
		task.ID = rand.Text()
		task.Revision = 1
	} else {
		if i < 0 {
			return plan.Task{}, ErrMissing
		}
		old := s.Tasks[i]
		if old.Revision != revision {
			return plan.Task{}, ErrConflict
		}
		task.Created = old.Created
		keepMarker = sameComparison(old.Spec, spec)
		keepStream = old.Action.IsInbox() && spec.Action.IsInbox() && sameSource(old.Spec, spec)
		keepNext = old.Enabled && spec.Enabled && sameTrigger(old.Trigger, spec.Trigger)
		if keepNext {
			task.Next = old.Next
		}
	}
	if task.Enabled {
		if err := e.ready(task); err != nil {
			return plan.Task{}, err
		}
	}
	if !keepNext && (task.Enabled || spec.Trigger.Type != "once") {
		dates, err := task.Trigger.Preview(now, 1)
		if err != nil {
			return plan.Task{}, err
		}
		if task.Enabled && len(dates) > 0 {
			task.Next = &dates[0]
		}
	}
	if i < 0 {
		s.Tasks = append([]plan.Task{task}, s.Tasks...)
	} else {
		s.Tasks[i] = task
		if !keepStream {
			delete(s.Streams, id)
		}
		if !keepMarker {
			delete(s.LastSent, id)
		}
	}
	b, err := json.Marshal(s.Tasks)
	if err != nil || len(b) > maxConfig {
		return plan.Task{}, errors.New("任务配置总量超过 8 MiB")
	}
	if err = e.commit(s); err != nil {
		return plan.Task{}, err
	}
	if j := e.active[id]; j != nil && !keepMarker && !keepStream {
		// A job already in flight must not reseed a newly edited definition.
		j.superseded = true
	}
	return taskCopy(task), nil
}

// Changes to scheduling or labels should not cause another download after a
// successful manual check. Use wire values so nil and empty header lists match.
func sameComparison(a, b plan.Spec) bool {
	left, right := a.Policy, b.Policy
	if !left.OnlyOnChange || !right.OnlyOnChange || left.SuccessData != right.SuccessData || left.SuccessEvent != right.SuccessEvent || left.JSONPointer != right.JSONPointer {
		return false
	}
	return sameSource(a, b)
}

func sameSource(a, b plan.Spec) bool {
	if !maps.Equal(a.Params, b.Params) {
		return false
	}
	x, err := json.Marshal(a.Action)
	y, other := json.Marshal(b.Action)
	return err == nil && other == nil && bytes.Equal(x, y)
}

func sameTrigger(a, b plan.Trigger) bool {
	return a.Type == b.Type && a.At == b.At && a.Every == b.Every && a.Clock == b.Clock && slices.Equal(a.Days, b.Days) && a.Cron == b.Cron && a.Zone == b.Zone && a.Event == b.Event
}
func (e *Engine) Toggle(id string, revision int, enabled bool) (plan.Task, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	i := index(e.state, id)
	if i < 0 {
		return plan.Task{}, ErrMissing
	}
	spec := e.state.Tasks[i].Spec
	if spec.Trigger.Type == "manual" && enabled {
		return plan.Task{}, errors.New("手动任务没有自动计划")
	}
	spec.Enabled = enabled
	return e.saveLocked(id, revision, spec)
}
func (e *Engine) Delete(id string, revision int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state.clone()
	i := index(s, id)
	if i < 0 {
		return ErrMissing
	}
	if s.Tasks[i].Revision != revision {
		return ErrConflict
	}
	if e.active[id] != nil {
		return ErrBusy
	}
	s.Tasks = slices.Delete(s.Tasks, i, i+1)
	delete(s.LastSent, id)
	delete(s.Streams, id)
	if err := e.commit(s); err != nil {
		return err
	}
	if e.checkpoints[id] {
		delete(e.checkpoints, id)
		if err := run.ClearCheckpoint(filepath.Join(e.db.path, "downloads"), id); err != nil {
			return errors.New("任务已删除，续传缓存未能清除，请在停止后检查下载目录")
		}
	}
	return nil
}
func (e *Engine) ClearCheckpoint(id string, revision int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return ErrStopped
	}
	i := index(e.state, id)
	if i < 0 {
		return ErrMissing
	}
	if e.state.Tasks[i].Revision != revision {
		return ErrConflict
	}
	if e.active[id] != nil {
		return ErrBusy
	}
	if !e.checkpoints[id] {
		return ErrMissing
	}
	if err := run.ClearCheckpoint(filepath.Join(e.db.path, "downloads"), id); err != nil {
		return err
	}
	delete(e.checkpoints, id)
	return nil
}

func (e *Engine) Pause(pause bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state.clone()
	s.Paused = pause
	return e.commit(s)
}

func (e *Engine) PutSecret(key, value string) error {
	if !plan.ValidKey(key) || value == "" || len(value) > 16384 || strings.ContainsRune(value, 0) {
		return errors.New("密钥名只能含字母、数字、下划线且不能以数字开头，值须为 1–16384 字节")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state.clone()
	if _, ok := s.Vault[key]; !ok && len(s.Vault) >= 128 {
		return errors.New("最多支持 128 个密钥")
	}
	s.Vault[key] = e.db.encrypt(key, value)
	return e.commit(s)
}
func (e *Engine) DeleteSecret(key string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state.clone()
	if _, ok := s.Vault[key]; !ok {
		return ErrMissing
	}
	for _, task := range s.Tasks {
		if task.Enabled && slices.Contains(task.SecretNames(), key) {
			return fmt.Errorf("请先暂停引用该密钥的任务「%s」", task.Name)
		}
	}
	delete(s.Vault, key)
	return e.commit(s)
}
