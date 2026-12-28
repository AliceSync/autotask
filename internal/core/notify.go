package core

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

// Only the status and display name of a channel go into execution history.
type Delivery struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
	HTTP  int    `json:"http,omitempty"`
	Error string `json:"error,omitempty"`
}
type Report struct {
	Deliveries []Delivery `json:"deliveries"`
}

func (r *Report) clone() *Report {
	if r == nil {
		return nil
	}
	return &Report{Deliveries: slices.Clone(r.Deliveries)}
}
func (r *Report) interrupt() {
	if r == nil {
		return
	}
	for i, d := range r.Deliveries {
		if d.State == "queued" {
			d.State, d.Error = "interrupted", "服务中断，未自动重发"
			r.Deliveries[i] = d
		}
	}
}

type noticeSender interface {
	Push(context.Context, plan.Channel, run.Notification) (int, error)
}
type noticeTarget struct {
	channel plan.Channel
	problem error
}
type noticePlan struct {
	scope   accessScope
	rule    *plan.Notify
	targets []noticeTarget
}
type attemptNotice struct {
	scope   accessScope
	channel plan.Channel
	message run.Notification
}

func (e *Engine) prepareNotices(spec plan.Spec) noticePlan {
	settings := e.state.Settings
	rule := settings.resolveNotice(spec.Notify)
	if rule == nil || rule.Mode != "custom" {
		return noticePlan{}
	}
	p := noticePlan{rule: rule, scope: e.scope}
	route := settings.route(spec.Action)
	for _, id := range rule.Channels {
		c, ok := settings.channel(id)
		if !ok {
			continue
		}
		bound, err := c.Bind(settings.Network, &route, e.secretValue)
		p.targets = append(p.targets, noticeTarget{bound, err})
	}
	return p
}
func noticeContent(rule *plan.Notify, rec Record, added int) run.Notification {
	start := rec.Queued
	if rec.Started != nil {
		start = *rec.Started
	}
	state := map[string]string{"success": "成功", "failed": "失败", "cancelled": "已取消", "timeout": "超时"}[rec.Status]
	duration := rec.Ended.Sub(start).Round(time.Millisecond)
	fields := map[string]string{
		"task": rec.Name, "task_id": rec.TaskID, "run_id": rec.ID, "status": state, "source": rec.Source,
		"time": rec.Ended.Format(time.RFC3339), "duration": duration.String(), "attempts": strconv.Itoa(rec.Attempts),
		"http_status": "—", "bytes": strconv.FormatInt(rec.Result.Size, 10), "added": strconv.Itoa(added),
	}
	if rec.Result.HTTPStatus > 0 {
		fields["http_status"] = strconv.Itoa(rec.Result.HTTPStatus)
	}
	title, body := rule.Render(fields)
	return run.Notification{Title: title, Message: body, RunID: rec.ID, TaskID: rec.TaskID, Status: rec.Status}
}

// Reserve queue capacity under the scheduler lock. The jobs themselves
// cannot become visible before the final run record commits.
func (e *Engine) stageNotices(p noticePlan, rec *Record) []attemptNotice {
	added := 0
	if stats := rec.Result.Subscription; stats != nil {
		added = stats.Added
	}
	if !p.rule.Match(rec.Status, added) {
		return nil
	}
	message := noticeContent(p.rule, *rec, added)
	report := &Report{}
	var ready []attemptNotice
	for _, target := range p.targets {
		c := target.channel
		d := Delivery{ID: c.ID, Name: c.Name, State: "queued"}
		switch {
		case target.problem != nil:
			d.State, d.Error = "failed", target.problem.Error()
		case e.closing:
			d.State, d.Error = "interrupted", "服务正在停止"
		case len(ready)+len(e.deliveries) >= cap(e.deliveries):
			d.State, d.Error = "skipped", "通知队列已满"
		default:
			ready = append(ready, attemptNotice{scope: p.scope, channel: c, message: message})
		}
		report.Deliveries = append(report.Deliveries, d)
	}
	rec.Notifications = report
	return ready
}
func (e *Engine) push(ctx context.Context, scope accessScope, ch plan.Channel, msg run.Notification) (d Delivery) {
	d = Delivery{ID: ch.ID, Name: ch.Name, State: "failed"}
	defer func() {
		if recover() != nil {
			d.State, d.Error = "failed", "推送过程中出现异常"
		}
	}()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(context.Canceled)
	sender, ok := scope.bind(e.runner, ctx, stop).(noticeSender)
	if !ok {
		d.Error = "当前执行器不支持推送"
		return d
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		d.State, d.Error = "interrupted", "服务正在停止"
		return d
	}
	code, err := sender.Push(ctx, ch, msg)
	d.HTTP = code
	switch {
	case err == nil:
		d.State = "sent"
	case errors.Is(context.Cause(ctx), errRevoked):
		d.State, d.Error = "interrupted", errRevoked.Error()
	case errors.Is(ctx.Err(), context.Canceled):
		d.State, d.Error = "interrupted", "服务中断，未自动重发"
	default:
		d.Error = explain(err)
	}
	return d
}
func (e *Engine) deliver() {
	for item := range e.deliveries {
		result := e.push(e.deliveryCtx, item.scope, item.channel, item.message)
		e.mu.Lock()
		s := e.state.clone()
		i := slices.IndexFunc(s.Runs, func(rec Record) bool { return rec.ID == item.message.RunID })
		if i >= 0 && s.Runs[i].Notifications != nil {
			report := s.Runs[i].Notifications.clone()
			for j, d := range report.Deliveries {
				if d.ID == result.ID {
					report.Deliveries[j] = result
				}
			}
			s.Runs[i].Notifications = report
			// Keep the delivery result in memory on a journal error. The usual
			// checkpoint recovery path will flush it, without retrying the POST.
			if err := e.execution(s); err != nil {
				e.fault = true
			} else {
				e.recovered()
			}
			e.state = s
		}
		e.mu.Unlock()
	}
}

// A fixed test message cannot expose output or real task parameters.
// A draft of the global network can be tested without saving it first.
type TestPushInput struct {
	Channel plan.Channel  `json:"channel"`
	Network *plan.Network `json:"network,omitempty"`
	TaskID  string        `json:"taskId,omitempty"`
}

func (e *Engine) TestPush(ctx context.Context, input TestPushInput) (Delivery, error) {
	if !e.testingPush.CompareAndSwap(false, true) {
		return Delivery{}, errors.New("已有试推送正在进行")
	}
	defer e.testingPush.Store(false)
	if err := input.Channel.Validate(); err != nil {
		return Delivery{}, err
	}
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return Delivery{}, ErrStopped
	}
	settings := e.state.Settings
	if input.Network != nil {
		if err := input.Network.Validate(false); err != nil {
			e.mu.Unlock()
			return Delivery{}, err
		}
		settings.Network = *input.Network
	}
	var a plan.Action
	if input.TaskID != "" {
		i := index(e.state, input.TaskID)
		if i < 0 {
			e.mu.Unlock()
			return Delivery{}, ErrMissing
		}
		a = e.state.Tasks[i].Action
	}
	route := settings.route(a)
	scope := e.scope
	c, err := input.Channel.Bind(settings.Network, &route, e.secretValue)
	e.mu.Unlock()
	if err != nil {
		return Delivery{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(e.deliveryCtx, cancel)
	defer stop()
	return e.push(ctx, scope, c, run.Notification{Title: "AutoTask · 测试通知", Message: "这是手动发送的测试通知，未执行任务。", Status: "test"}), nil
}

type DeliveryPath struct {
	Name    string       `json:"name"`
	Type    string       `json:"type"`
	Network plan.Network `json:"network"`
}
