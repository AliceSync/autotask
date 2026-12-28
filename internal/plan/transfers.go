package plan

import (
	"errors"
	"strings"
)

func (r Transfer) ValidateParts() error {
	if r.Connections < 0 || r.Connections > 16 || r.PartRetries < 0 || r.PartRetries > 5 || r.ChunkMB < 0 || r.ChunkMB > 128 {
		return errors.New("分片连接数应为 1–16，分片大小 1–128 MiB，单片重试 0–5 次")
	}
	if r.Resume && (r.Connections < 2 || !hashRE.MatchString(r.SHA256)) {
		return errors.New("断点续传需要启用分片，并提供 64 位预期 SHA-256")
	}
	if r.RangePolicy != "" && r.RangePolicy != "auto" && r.RangePolicy != "range" && r.RangePolicy != "strict" {
		return errors.New("请选择有效的分片校验策略")
	}
	if r.Connections < 2 {
		if r.ChunkMB != 0 || r.PartRetries != 0 || r.RangePolicy != "" {
			return errors.New("使用单连接下载时请移除分片设置")
		}
		return nil
	}
	if r.Method != "GET" || r.Body != "" || r.ChunkMB < 1 {
		return errors.New("分片下载只支持无正文的 GET，分片大小至少 1 MiB")
	}
	for _, h := range r.Headers {
		switch strings.ToLower(h.Name) {
		case "range", "if-range", "if-modified-since", "if-unmodified-since", "if-none-match", "if-match", "accept-encoding":
			return errors.New("分片下载自动管理 Range、条件请求和 Accept-Encoding，请移除冲突的请求头")
		}
	}
	return nil
}

func (s Spec) checkHandoff() error {
	p, a := s.Policy, s.Action
	if p.OnlyOnChange && p.SuccessData != "json" && p.SuccessData != "http_status" && !(a.IsFile() && p.SuccessData == "sha256") {
		return errors.New("仅变化时发送适用于 JSON 字段、HTTP 状态码和文件输出的 SHA-256")
	}
	if p.SuccessData != "" && p.SuccessEvent == "" {
		return errors.New("传递运行结果需要先指定成功事件")
	}
	if p.JSONPointer != "" && p.SuccessData != "json" {
		return errors.New("仅 JSON 字段传递可填写 JSON Pointer")
	}
	switch p.SuccessData {
	case "", "run_id":
	case "file", "sha256":
		if !a.IsFile() {
			return errors.New("文件路径和摘要仅适用于文件或版本归档")
		}
	case "http_status":
		if a.Type != "http" || a.IsInbox() {
			return errors.New("该任务没有可传递的 HTTP 状态码")
		}
	case "count", "items", "first_title", "first_link", "first_attachment":
		if !a.IsInbox() {
			return errors.New("只有订阅收件箱可传递新条目")
		}
		if p.SuccessData != "count" && len(s.SecretNames()) != 0 {
			return errors.New("使用密钥的订阅只能通知新增数量或运行 ID")
		}
	case "json":
		if a.Destination() != "response" || len(s.SecretNames()) > 0 {
			return errors.New("仅未引用密钥的 HTTP 任务可转发响应字段")
		}
		return ValidatePointer(p.JSONPointer)
	default:
		return errors.New("未知的成功事件数据类型")
	}
	return nil
}

func ValidatePointer(ptr string) error {
	if !strings.HasPrefix(ptr, "/") || len(ptr) > 512 || strings.Count(ptr, "/") > 32 || !ValidHeaderValue(ptr) {
		return errors.New("填写以 / 开头的 JSON Pointer，例如 /data/items/0/id，最多 32 层")
	}
	for _, part := range strings.Split(ptr[1:], "/") {
		if SensitiveHeader(part) {
			return errors.New("请勿将可能包含凭据的字段转发给后续事件")
		}
		if strings.Contains(strings.NewReplacer("~1", "", "~0", "").Replace(part), "~") {
			return errors.New("JSON Pointer 的 ~ 只可写为 ~0 或 ~1")
		}
	}
	return nil
}
