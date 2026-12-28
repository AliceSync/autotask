package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"autotask/internal/plan"
	"autotask/internal/run"
)

// Inspection never starts a job, makes a DNS lookup or decrypts a secret.
type Inspection struct {
	Subscribers   []Subscriber   `json:"subscribers,omitempty"`
	RunID         string         `json:"runId,omitempty"`
	Review        string         `json:"review,omitempty"`
	NoticeEvents  []string       `json:"noticeEvents,omitempty"`
	Notifications []DeliveryPath `json:"notifications,omitempty"`
	Route         *plan.Network  `json:"route,omitempty"`
	ClockURL      string         `json:"clockURL,omitempty"`
	Action        plan.Action    `json:"action"`
	Dates         []time.Time    `json:"dates"`
	Keys          []string       `json:"keys"`
	Warnings      []string       `json:"warnings"`
}

func needsBootstrap(raw, bootstrap string) bool {
	if bootstrap != "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	_, err = netip.ParseAddr(host)
	return err != nil && host != "localhost" && !strings.HasSuffix(host, ".localhost")
}

func (p *Inspection) networkWarnings(prefix string, route plan.Network) {
	if route.Proxy.SecretRef != "" && !strings.HasPrefix(route.Proxy.URL, "https://") {
		p.Warnings = append(p.Warnings, prefix+"HTTP 或 SOCKS5 代理凭据未由代理链路加密，仅在受信网络中使用。")
	}
	if route.DNS.Mode == "doh" && needsBootstrap(route.DNS.URL, route.DNS.Bootstrap) {
		p.Warnings = append(p.Warnings, prefix+"DoH 解析器未指定引导 IP，系统 DNS 将先解析其域名。")
	}
	if route.Proxy.Mode == "custom" && needsBootstrap(route.Proxy.URL, route.Proxy.Bootstrap) {
		p.Warnings = append(p.Warnings, prefix+"代理未指定引导 IP，系统 DNS 将先解析其域名。")
	}
}

// A broken notification must not block the business action. Check literal
// destinations and infrastructure only. Never read secret-backed addresses.
func (p *Inspection) inspectNotices(s Settings, spec plan.Spec, caps plan.Capabilities) {
	rule := s.resolveNotice(spec.Notify)
	if rule == nil || rule.Mode != "custom" {
		return
	}
	p.NoticeEvents = append([]string(nil), rule.On...)
	route := s.route(spec.Action)
	for _, id := range rule.Channels {
		c, ok := s.channel(id)
		if !ok {
			continue
		}
		n := c.Network.Resolve(s.Network, &route)
		p.Notifications = append(p.Notifications, DeliveryPath{Name: c.Name, Type: c.Type, Network: n})
		prefix := "渠道「" + c.Name + "」的"
		if c.URL != "" {
			if err := run.CheckHost(c.URL, caps.Private); err != nil {
				p.Warnings = append(p.Warnings, prefix+err.Error())
			}
		}
		if p.Route != nil && *p.Route == n {
			continue
		}
		if err := run.CheckNetwork(n, caps); err != nil {
			p.Warnings = append(p.Warnings, prefix+"网络配置不可用。"+err.Error())
		}
		p.networkWarnings(prefix, n)
	}
}

// Subscriber is an enabled, direct event destination at inspection time.
// Dispatch will still check its current configuration and capacity later.
type Subscriber struct {
	TaskID   string `json:"taskId"`
	Revision int    `json:"revision"`
	Event    string `json:"event"`
	Name     string `json:"name"`
	Type     string `json:"type"`
}

func (e *Engine) subscribersLocked(id string, s plan.Spec) []Subscriber {
	var event string
	if s.Action.Event != nil {
		event = s.Action.Event.Name
	}
	if event == "" && s.Policy.SuccessEvent == "" && s.Policy.FailureEvent == "" {
		return nil
	}
	var targets []Subscriber
	for _, t := range e.state.Tasks {
		if !t.Enabled || t.Trigger.Type != "event" || t.ID == id {
			continue // a running task cannot trigger itself
		}
		name := t.Trigger.Event
		if name == event || name == s.Policy.SuccessEvent || name == s.Policy.FailureEvent {
			targets = append(targets, Subscriber{t.ID, t.Revision, name, t.Name, t.Action.DisplayType()})
		}
	}
	return targets
}

// The last previews live in a bounded ring. Eviction or restart always
// invalidates the token. Never reconstruct a forgotten review as a new job.
// No parameters, secrets or authentication tokens are retained here.
type manualReview struct {
	token, runID string
	digest       [sha256.Size]byte
	submitted    bool
}

func (e *Engine) lookupReview(token string) *manualReview {
	if token != "" {
		for i := range e.reviews {
			if e.reviews[i].token == token {
				return &e.reviews[i]
			}
		}
	}
	return nil
}

// reviewKey is a stale form check, never an access credential. It uses
// configuration revisions and public identifiers, not vault contents.
// The caller holds the scheduler lock, as it does during actual admission.
func (e *Engine) reviewKey(id string, revision int, values map[string]string, targets []Subscriber) [sha256.Size]byte {
	if len(values) == 0 {
		values = nil
	}
	data, _ := json.Marshal([]any{e.start.UnixNano(), id, revision, values, targets, e.keyRevision,
		e.state.Settings.Revision, e.permissions.Revision, e.limits.Revision})
	return sha256.Sum256(data)
}

func (e *Engine) Inspect(s plan.Spec) (Inspection, error) {
	s = s.Clone()
	s.Defaults()
	if err := s.Validate(); err != nil {
		return Inspection{}, err
	}
	return e.inspect(s, "", 0, nil)
}

// PreviewRun uses the saved definition, unmodified parameter defaults, and
// the empty event that a manual submission receives. No job is admitted.
func (e *Engine) PreviewRun(id string, revision int, values map[string]string) (Inspection, error) {
	task, err := e.Task(id)
	if err != nil {
		return Inspection{}, err
	}
	if task.Revision != revision {
		return Inspection{}, ErrConflict
	}
	return e.inspect(task.Spec, id, revision, values)
}

func (e *Engine) inspect(s plan.Spec, id string, revision int, values map[string]string) (Inspection, error) {
	result := Inspection{Warnings: []string{}}
	now := time.Now()
	vars := plan.Variables{Time: now, RunID: "preview-run", TaskID: "preview-task", Overrides: values, Secrets: func(key string) (string, bool) { return "MASKED_" + key, true }}
	if id != "" {
		vars.TaskID = id
		vars.RunID = rand.Text()
	} else if s.Trigger.Type == "event" {
		vars.Event = plan.Event{Name: s.Trigger.Event, Data: "preview-data"}
	}
	a, err := s.Render(vars)
	if err != nil {
		return result, err
	}
	result.Action = a
	result.Keys = s.SecretNames()
	if id == "" {
		result.Dates, err = s.Trigger.Preview(now, 3)
		if err != nil {
			result.Warnings = append(result.Warnings, err.Error())
		}
	}
	e.mu.Lock()
	result.Subscribers = e.subscribersLocked(id, s)
	if id != "" {
		// Rendering can be expensive. Recheck the revision after acquiring
		// the lock instead of tying up workers during template expansion.
		i := index(e.state, id)
		if i < 0 || e.state.Tasks[i].Revision != revision {
			e.mu.Unlock()
			return Inspection{}, ErrConflict
		}
		result.Review, result.RunID = rand.Text(), vars.RunID
		e.reviews[e.reviewSlot] = manualReview{token: result.Review, runID: result.RunID,
			digest: e.reviewKey(id, revision, values, result.Subscribers)}
		e.reviewSlot = (e.reviewSlot + 1) % len(e.reviews)
	}
	blocked := e.ready(plan.Task{Spec: s})
	if err := e.state.Settings.checkChannels(s.Notify); err != nil {
		result.Warnings = append(result.Warnings, err.Error())
	}
	if a.UsesNetwork() {
		if a.Program != nil {
			result.Warnings = append(result.Warnings, "只为当前子进程设置代理环境变量。忽略环境变量的程序可自行联网，本机执行没有沙箱。")
		}
		route := e.state.Settings.route(a)
		result.Route = &route
		result.networkWarnings("", route)
	}
	result.inspectNotices(e.state.Settings, s, e.permissions.Capabilities)
	paused := e.state.Paused
	connections := e.limits.Connections
	e.mu.Unlock()
	if blocked != nil {
		result.Warnings = append(result.Warnings, blocked.Error())
	}
	if paused {
		result.Warnings = append(result.Warnings, "调度器当前处于暂停状态")
	}
	if o := a.Output; o != nil && o.Connections > 1 {
		result.Warnings = append(result.Warnings, "每次响应内容都可能变化的服务建议单连接。多连接时将先探测 Range 支持和文件版本。")
		if o.RangePolicy == "range" && o.SHA256 == "" {
			result.Warnings = append(result.Warnings, "已允许无版本标识的分片。范围正确仍可能混合不同版本，建议提供 SHA-256。")
		}
	}
	if b := a.Output; b != nil && b.Keep > 0 {
		result.Warnings = append(result.Warnings, "新归档成功后，会清理同一任务、来源、文件名和认证配置下超过保留份数的历史。请独立保留重要副本。")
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
	if b := a.Auth; b != nil {
		if b.Target() == "query" {
			result.Warnings = append(result.Warnings, "查询密钥仅在发送时加入地址，目标站及其反向代理可能记录完整查询串。")
		}
		if b.Exchange != nil {
			result.Warnings = append(result.Warnings, "将先向独立令牌端点发送凭据。请核对该站点、返回字段和业务地址均可信。不会写回刷新令牌。")
		}
		if b.Type == "digest" {
			result.Warnings = append(result.Warnings, "Digest 先发送未带认证的请求，收到 401 质询后最多再发送一次。")
		}
	}
	if a.Request != nil && a.Request.Preview && (a.Identity != nil || a.Auth != nil) {
		result.Warnings = append(result.Warnings, "认证请求不会保存响应预览。")
	}
	if b := a.Auth; b != nil && b.Signing != nil {
		rule := b.Signing
		if rule.ClockPath != "" {
			target, err := plan.CheckURL(a.Request.URL)
			if err != nil {
				return result, err
			}
			result.ClockURL, err = rule.ClockURL(target)
			if err != nil {
				return result, err
			}
		}
		if rule.TimestampFormat == "" && rule.NonceFormat == "" {
			result.Warnings = append(result.Warnings, "签名未包含时间或随机数。相同输入会得到相同签名，请确认协议的防重放措施。")
		}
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
