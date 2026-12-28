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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

var (
	ErrMissing       = errors.New("未找到该记录")
	ErrConflict      = errors.New("配置已被修改，请重新载入再编辑")
	ErrReviewExpired = errors.New("本次预检已失效，请重新预检。若已提交，请先核对运行历史")
	ErrReviewChanged = errors.New("本次参数、联动任务、密钥或实例设置已变化，请重新预检后再确认运行")
	ErrBusy          = errors.New("该任务正在运行或排队")
	ErrFull          = errors.New("执行队列已满")
	ErrPaused        = errors.New("调度器已暂停，请先恢复")
	ErrStopped       = errors.New("服务正在停止")
	ErrStorage       = errors.New("保存状态失败，已暂停接收新运行，请检查磁盘空间及权限")
)

const queueLimit = 64

// RetryAttempt records only timing and status codes for a failed attempt
// that was scheduled to retry. No headers, body, arguments, or raw errors.
type RetryAttempt struct {
	Started    time.Time `json:"started"`
	DurationMS int64     `json:"durationMs"`
	Wait       int       `json:"wait"`
	Timeout    bool      `json:"timeout,omitempty"`
	HTTPStatus int       `json:"httpStatus,omitempty"`
	ExitCode   int       `json:"exitCode,omitempty"`
}

// A log is immutable once published, preserving comparable journal records.
type RetryLog []RetryAttempt

type Record struct {
	RetryLog      *RetryLog  `json:"retryLog,omitempty"`
	Notifications *Report    `json:"notifications,omitempty"`
	ID            string     `json:"id"`
	TaskID        string     `json:"taskId"`
	Name          string     `json:"name"`
	Type          string     `json:"type"`
	Revision      int        `json:"revision"`
	Source        string     `json:"source"`
	EventName     string     `json:"eventName,omitempty"`
	ParentID      string     `json:"parentId,omitempty"`
	RootID        string     `json:"rootId,omitempty"`
	Status        string     `json:"status"`
	Queued        time.Time  `json:"queued"`
	Started       *time.Time `json:"started,omitempty"`
	Ended         *time.Time `json:"ended,omitempty"`
	Attempts      int        `json:"attempts"`
	RetryAt       *time.Time `json:"retryAt,omitempty"` // live only, never replayed after restart
	Error         string     `json:"error,omitempty"`
	Result        run.Result `json:"result"`
}

type TaskItem struct {
	Notify            *plan.Notify `json:"notify,omitempty"`
	ID                string       `json:"id"`
	Revision          int          `json:"revision"`
	Name              string       `json:"name"`
	Notes             string       `json:"notes,omitempty"`
	Type              string       `json:"type"`
	Enabled           bool         `json:"enabled"`
	Trigger           plan.Trigger `json:"trigger"`
	Next              *time.Time   `json:"next,omitempty"`
	Updated           time.Time    `json:"updated"`
	Blocked           string       `json:"blocked,omitempty"`
	BlockedPermission string       `json:"blockedPermission,omitempty"`
	Unread            int          `json:"unread,omitempty"`
	Checkpoint        bool         `json:"checkpoint,omitempty"`
	Destination       string       `json:"destination,omitempty"`
}
type Snapshot struct {
	Settings     Settings    `json:"settings"`
	Tasks        []TaskItem  `json:"tasks"`
	Runs         []Record    `json:"runs"`
	Secrets      []string    `json:"secrets"`
	Capabilities Permissions `json:"capabilities"`
	Limits       Limits      `json:"limits"`
	Running      int         `json:"running"`
	Downloading  int         `json:"downloading"`
	Connections  int         `json:"connections"`
	Paused       bool        `json:"paused"`
	Fault        bool        `json:"fault"`
	Now          time.Time   `json:"now"`
	Started      time.Time   `json:"started"`
	Directory    string      `json:"directory"`
	Inbox        InboxStats  `json:"inbox"`
	HistoryLimit int         `json:"historyLimit"`
}

type executor interface {
	Do(context.Context, plan.Action) (run.Result, error)
	Capabilities() plan.Capabilities
}
type Engine struct {
	permissions          Permissions
	reviews              [512]manualReview
	reviewSlot           int
	keyRevision          uint64 // local to this process, counts successful vault updates
	scope                accessScope
	deliveries           chan attemptNotice
	deliveryCtx          context.Context
	stopDelivery         context.CancelFunc
	testingPush          atomic.Bool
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
	now := time.Now()
	for i := range s.Runs {
		r := &s.Runs[i]
		r.Notifications.interrupt()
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
	e.permissions = s.Permissions.effective(runner.Capabilities())
	e.scope.apply(e.permissions.Capabilities)
	e.checkpoints = make(map[string]bool)
	for _, t := range s.Tasks {
		if run.HasTaskCheckpoint(dir, t.ID) {
			e.checkpoints[t.ID] = true
		}
	}
	e.cond = sync.NewCond(&e.mu)
	e.deliveryCtx, e.stopDelivery = context.WithCancel(context.Background())
	e.deliveries = make(chan attemptNotice, 64)
	for range 2 {
		e.group.Go(e.deliver)
	}
	e.group.Go(e.loop)
	for range 16 {
		e.group.Go(e.worker)
	}
	return e, nil
}

func validateState(s state) error {
	bad := errors.New("任务状态不完整，已停止以保护原始文件")
	if s.Permissions.Revision < 0 || s.Permissions.Revision >= 1<<53-1 || s.Settings.validate() != nil || len(s.Tasks) > maxTasks || len(s.Vault) > 128 || len(s.LastSent) > len(s.Tasks) {
		return bad
	}
	for _, r := range s.Runs {
		if r.RetryAt != nil {
			return bad
		}
		if r.RetryLog == nil {
			continue
		}
		log := *r.RetryLog
		if len(log) == 0 || len(log) > 5 || len(log) > r.Attempts {
			return bad
		}
		for _, v := range log {
			if v.Started.IsZero() || v.DurationMS < 0 || v.Wait < 1 || v.Wait > 3600 {
				return bad
			}
		}
	}
	seen := map[string]bool{}
	for _, task := range s.Tasks {
		if task.Revision < 1 || task.ID == "" || seen[task.ID] || task.Spec.Validate() != nil || s.Settings.checkChannels(task.Notify) != nil {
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
	e.stopDelivery()
	close(e.deliveries)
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
	e.scope.apply(plan.Capabilities{})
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
	e.recovered()
	return nil
}

// Recovery can come from a successful notification flush, cancellation,
// configuration change, or the scheduler. Wake blocked workers in all cases.
func (e *Engine) recovered() {
	if e.fault {
		e.fault = false
		e.cond.Broadcast()
	}
}

func (e *Engine) ready(t plan.Task) error {
	return e.readyWith(t, e.permissions.Capabilities)
}

func (e *Engine) readyWith(t plan.Task, caps plan.Capabilities) error {
	if err := t.Ready(caps, func(key string) bool { _, ok := e.state.Vault[key]; return ok }); err != nil {
		return err
	}
	if t.Action.UsesNetwork() {
		if err := e.checkRoute(t.Action, caps); err != nil {
			return err
		}
	}
	if r := t.Action.Request; r != nil {
		if b := t.Action.Auth; b != nil && b.Exchange != nil {
			if err := run.CheckHost(b.Exchange.URL, caps.Private); err != nil {
				return err
			}
		}
		return run.CheckHost(r.URL, caps.Private)
	}
	return nil
}
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	view := Snapshot{Settings: e.state.Settings.clone(),
		Tasks: []TaskItem{}, Runs: slices.Clone(e.state.Runs), Secrets: slices.Sorted(maps.Keys(e.state.Vault)),
		Capabilities: e.permissions, Limits: e.limits, Running: e.running, Downloading: e.downloading, Connections: e.pool.Used(), Paused: e.state.Paused, Fault: e.fault,
		Now: time.Now(), Started: e.start, Directory: e.db.path, HistoryLimit: maxHistory,
	}
	if view.Secrets == nil {
		view.Secrets = []string{}
	}
	var unread map[string]int
	view.Inbox, unread = inboxStats(e.state)
	for _, t := range e.state.Tasks {
		item := TaskItem{Notify: t.Notify.Clone(), Unread: unread[t.ID], Checkpoint: e.checkpoints[t.ID], ID: t.ID, Revision: t.Revision, Name: t.Name, Notes: t.Notes, Type: t.Action.DisplayType(), Destination: t.Action.Destination(), Enabled: t.Enabled, Trigger: t.Trigger, Next: t.Next, Updated: t.Updated}
		item.Trigger.Days = slices.Clone(t.Trigger.Days)
		item.Next = copyValue(t.Next)
		if item.Notify != nil {
			item.Notify.Title, item.Notify.Message = "", ""
		}
		if err := e.ready(t); err != nil {
			item.Blocked = err.Error()
			item.BlockedPermission = e.blockedPermission(t)
		}
		view.Tasks = append(view.Tasks, item)
	}
	for i := range view.Runs {
		view.Runs[i].RetryLog = nil // attempt details are fetched on demand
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

func copyValue[T any](v *T) *T {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func taskCopy(t plan.Task) plan.Task {
	t.Spec = t.Spec.Clone()
	t.Next = copyValue(t.Next)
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
	if err := s.Settings.checkChannels(spec.Notify); err != nil {
		return plan.Task{}, err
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
	if a.Type != b.Type {
		return false
	}
	if a.Type == "interval" {
		return a.Every == b.Every
	}
	// Compare the already validated weekly selection as a set: the WebUI
	// displays Monday first, while a definition can list Sunday first.
	if a.Type == "weekly" {
		days := func(v []int) uint8 {
			var mask uint8
			for _, d := range v {
				mask |= 1 << d
			}
			return mask
		}
		if days(a.Days) != days(b.Days) {
			return false
		}
		a.Days, b.Days = nil, nil
	}
	if a.Zone == "" {
		a.Zone = "Local"
	}
	if b.Zone == "" {
		b.Zone = "Local"
	}
	return a.At == b.At && a.Every == b.Every && a.Clock == b.Clock && slices.Equal(a.Days, b.Days) && a.Cron == b.Cron && a.Zone == b.Zone && a.Event == b.Event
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
		if err := run.ClearTaskCheckpoint(e.db.path, id); err != nil {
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
	if err := run.ClearTaskCheckpoint(e.db.path, id); err != nil {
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
	return e.commitVault(s)
}
func (e *Engine) DeleteSecret(key string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.state.clone()
	if _, ok := s.Vault[key]; !ok {
		return ErrMissing
	}
	if s.Settings.uses(key) {
		return errors.New("实例设置仍在使用该密钥，请先解除引用")
	}
	for _, task := range s.Tasks {
		if task.Enabled && (slices.Contains(task.SecretNames(), key) || task.Action.UsesNetwork() && plan.RefName(s.Settings.route(task.Action).Proxy.SecretRef) == key) {
			return fmt.Errorf("请先暂停引用该密钥的任务「%s」", task.Name)
		}
	}
	delete(s.Vault, key)
	return e.commitVault(s)
}

func (e *Engine) commitVault(s state) error {
	if err := e.commit(s); err != nil {
		return err
	}
	e.keyRevision++
	return nil
}
