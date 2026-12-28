package core

import (
	"errors"
	"path/filepath"
	"time"

	"autotask/internal/run"
)

// Limits is the effective concurrency policy. An explicitly supplied startup
// override is temporary until an administrator saves the form.
type Limits struct {
	Revision    int `json:"revision"`
	Workers     int `json:"workers"`
	Downloads   int `json:"downloads"`
	Connections int `json:"connections"`
}

func (v Limits) validate() error {
	if v.Workers < 1 || v.Workers > 16 || v.Downloads < 1 || v.Downloads > 16 || v.Connections < 1 || v.Connections > 32 || v.Revision < 0 {
		return errors.New("总任务数和同时下载数应为 1–16，下载连接总数应为 1–32")
	}
	return nil
}

func chooseLimits(saved *Limits, override Limits) (Limits, error) {
	l := Limits{Workers: 4, Downloads: 4, Connections: 8}
	if saved != nil {
		l = *saved
		if l.Revision < 1 || l.validate() != nil {
			return Limits{}, errors.New("已保存的并发设置无效，已保留原文件")
		}
	}
	if override.Workers != 0 {
		l.Workers = override.Workers
	}
	if override.Downloads != 0 {
		l.Downloads = override.Downloads
	}
	if override.Connections != 0 {
		l.Connections = override.Connections
	}
	return l, l.validate()
}

// Concurrency overrides are temporary. The three permission flags supply
// defaults only for switches that have never been set on this instance.
type Options struct {
	Limits          Limits
	AllowExec       bool
	AllowPrivate    bool
	AllowLocalProxy bool
}

func Open(dir string, o Options) (*Engine, error) {
	r := run.Runner{
		AllowExec: o.AllowExec, AllowPrivate: o.AllowPrivate, AllowLocalProxy: o.AllowLocalProxy,
		Downloads: filepath.Join(dir, "downloads"), Archives: filepath.Join(dir, "archives"),
	}
	return startEngine(dir, o.Limits, r)
}
func (e *Engine) SetLimits(v Limits) (Limits, error) {
	if err := v.validate(); err != nil {
		return Limits{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if v.Revision != e.limits.Revision {
		return Limits{}, ErrConflict
	}
	v.Revision++
	s := e.state.clone()
	s.Limits = &v
	if err := e.commit(s); err != nil {
		return Limits{}, err
	}
	e.limits = v
	e.pool.Resize(v.Connections)
	e.cond.Broadcast()
	return v, nil
}

func (j *job) isDownload() bool {
	return j.task.Action.IsFile()
}

// A blocked file transfer must not reserve a worker or strand smaller
// non-download jobs behind it. In-flight work drains on a limit reduction.
func (e *Engine) nextJob() *job {
	if e.running >= e.limits.Workers || e.fault && !e.closing {
		return nil
	}
	now := time.Now()
	for i, j := range e.queue {
		if j.retryAt.After(now) && j.ctx.Err() == nil {
			continue
		}
		if j.isDownload() && e.downloading >= e.limits.Downloads {
			continue
		}
		copy(e.queue[i:], e.queue[i+1:])
		e.queue[len(e.queue)-1] = nil
		e.queue = e.queue[:len(e.queue)-1]
		e.running++
		if j.isDownload() {
			e.downloading++
		}
		return j
	}
	return nil
}

func (e *Engine) liveRecord(rec Record) Record {
	rec.Notifications = rec.Notifications.clone()
	rec.Started, rec.Ended = copyValue(rec.Started), copyValue(rec.Ended)
	rec.Result.Subscription = copyValue(rec.Result.Subscription)
	rec.Result.ExitCode = copyValue(rec.Result.ExitCode)
	rec.Result.Transfer = copyValue(rec.Result.Transfer)
	if rec.RetryLog != nil {
		log := append(RetryLog(nil), (*rec.RetryLog)...)
		rec.RetryLog = &log
	}
	if j := e.active[rec.TaskID]; j != nil && j.id == rec.ID && rec.Ended == nil {
		rec.Result.Transfer = j.progress.Snapshot()
		if !j.retryAt.IsZero() {
			when := j.retryAt
			rec.RetryAt = &when
		}
	}
	return rec
}
