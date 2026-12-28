package core

import (
	"encoding/json"
	"strings"
	"time"

	"autotask/internal/plan"
)

// Inspection never starts a job, makes a DNS lookup or decrypts a secret.
type Inspection struct {
	Action   plan.Action `json:"action"`
	Dates    []time.Time `json:"dates"`
	Keys     []string    `json:"keys"`
	Warnings []string    `json:"warnings"`
}

func (e *Engine) Inspect(s plan.Spec) (Inspection, error) {
	result := Inspection{Warnings: []string{}}
	s = s.Clone()
	s.Defaults()
	if err := s.Validate(); err != nil {
		return result, err
	}
	now := time.Now()
	vars := plan.Variables{Time: now, RunID: "preview-run", TaskID: "preview-task", Secrets: func(key string) (string, bool) { return "MASKED_" + key, true }}
	if s.Trigger.Type == "event" {
		vars.Event = plan.Event{Name: s.Trigger.Event, Data: "preview-data"}
	}
	a, err := s.Render(vars)
	if err != nil {
		return result, err
	}
	result.Action = a
	result.Keys = s.SecretNames()
	result.Dates, err = s.Trigger.Preview(now, 3)
	if err != nil {
		result.Warnings = append(result.Warnings, err.Error())
	}
	e.mu.Lock()
	blocked := e.ready(plan.Task{Spec: s})
	paused := e.state.Paused
	connections := e.limits.Connections
	e.mu.Unlock()
	if blocked != nil {
		result.Warnings = append(result.Warnings, blocked.Error())
	}
	if paused {
		result.Warnings = append(result.Warnings, "调度器当前处于暂停状态")
	}
	if b := a.Output; b != nil && b.Keep > 0 {
		result.Warnings = append(result.Warnings, "新归档成功后，会清理同一任务、来源、格式和认证引用下超过保留份数的历史。请独立保留重要副本。")
	}
	if s.Policy.SuccessData == "json" {
		result.Warnings = append(result.Warnings, "指定的 JSON 字段将在成功后传给订阅者。请确认字段不敏感，且下游不会将其当作代码执行。")
	}
	if a.IsInbox() {
		if a.Request.Follow {
			result.Warnings = append(result.Warnings, "允许同源跳转时不发送条件请求，仍按条目标识去重。")
		}
		if mode := s.Policy.SuccessData; mode == "items" || mode == "first_title" || mode == "first_link" || mode == "first_attachment" {
			result.Warnings = append(result.Warnings, "订阅内容来自外部。请仅传给可信订阅者，避免将条目、链接或摘要作为指令运行。")
		}
	}
	if a.Signed() {
		result.Warnings = append(result.Warnings, "仅保存完整密文，不解密。此认证密钥也可用于恢复，请妥善保管。")
	}
	if r := a.Output; r != nil {
		if r.Resume {
			result.Warnings = append(result.Warnings, "已开启断点续传，取消或中断后将保留私有分片缓存。再次运行会重新探测并校验。")
		}
		if r.Connections > connections {
			result.Warnings = append(result.Warnings, "单文件并发高于实例的下载连接总数，将遵守实例上限。")
		}
		if r.Replace {
			result.Warnings = append(result.Warnings, "下载成功时会替换同名文件")
		}
	}
	if r := a.Request; r != nil {
		for _, h := range r.Headers {
			if strings.EqualFold(h.Name, "Content-Type") && strings.Contains(strings.ToLower(h.Value), "json") && r.Body != "" && !json.Valid([]byte(r.Body)) {
				result.Warnings = append(result.Warnings, "按预检值展开的正文不是有效 JSON，请核对引号和变量编码")
				break
			}
		}
		if strings.Contains(r.URL, "REDACTED") || strings.Contains(r.Body, "REDACTED") {
			result.Warnings = append(result.Warnings, "仍含导入时遮盖的字段，请复核 REDACTED 占位符")
		}
	}
	if s.Policy.Retries > 0 {
		result.Warnings = append(result.Warnings, "已开启重试，请确认重复执行不会产生额外副作用")
	}
	return result, nil
}
