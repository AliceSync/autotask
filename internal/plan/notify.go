package plan

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"autotask/internal/jsondata"
)

// Task definitions refer to named channels. Provider credentials never
// become part of an exported task, not even as copied channel settings.
type Notify struct {
	Mode     string   `json:"mode"`
	Channels []string `json:"channels,omitempty"`
	On       []string `json:"on,omitempty"`
	Title    string   `json:"title,omitempty"`
	Message  string   `json:"message,omitempty"`
}

func (v *Notify) Clone() *Notify {
	if v == nil {
		return nil
	}
	c := *v
	c.Channels = slices.Clone(v.Channels)
	c.On = slices.Clone(v.On)
	return &c
}
func (v *Notify) Match(status string, added int) bool {
	if v == nil || v.Mode != "custom" {
		return false
	}
	if status == "success" {
		return slices.Contains(v.On, "success") || added > 0 && slices.Contains(v.On, "items")
	}
	if status == "failed" || status == "timeout" {
		return slices.Contains(v.On, "failure")
	}
	return status == "cancelled" && slices.Contains(v.On, "cancelled")
}

var channelID = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
var noticeVar = regexp.MustCompile(`\{\{(task|status|task_id|run_id|source|time|duration|attempts|http_status|bytes|added)\}\}`)

func (v *Notify) Validate(global bool) error {
	if v == nil {
		return nil
	}
	if v.Mode == "off" || !global && (v.Mode == "" || v.Mode == "inherit") {
		if len(v.Channels) > 0 || len(v.On) > 0 || v.Title != "" || v.Message != "" {
			return errors.New("只有自定义通知可以设置渠道、条件和模板")
		}
		return nil
	}
	if v.Mode != "custom" || len(v.Channels) < 1 || len(v.Channels) > 16 || len(v.On) == 0 || len(v.On) > 4 {
		return errors.New("请选择通知条件和 1–16 个推送渠道")
	}
	for i, id := range v.Channels {
		if !channelID.MatchString(id) || slices.Contains(v.Channels[:i], id) {
			return errors.New("通知渠道标识无效或重复")
		}
	}
	for i, event := range v.On {
		if !slices.Contains([]string{"success", "failure", "items", "cancelled"}, event) || slices.Contains(v.On[:i], event) {
			return errors.New("通知条件无效或重复")
		}
	}
	if len(v.Title) > 240 || !ValidHeaderValue(v.Title) || len(v.Message) > 2048 || strings.ContainsRune(v.Message, 0) {
		return errors.New("通知标题最长 240 字节，正文最长 2048 字节")
	}
	for _, t := range []string{v.Title, v.Message} {
		clean := noticeVar.ReplaceAllString(t, "")
		if strings.Contains(clean, "{{") || strings.Contains(clean, "}}") {
			return errors.New("通知模板只允许使用列出的运行元数据，不能引用密钥、参数或输出")
		}
	}
	return nil
}
func (v Notify) Render(fields map[string]string) (string, string) {
	render := func(s string) string {
		return noticeVar.ReplaceAllStringFunc(s, func(tok string) string { return fields[tok[2:len(tok)-2]] })
	}
	title, message := v.Title, v.Message
	if title == "" {
		title = "AutoTask · {{status}}"
	}
	if message == "" {
		message = "{{task}} · {{status}}\n耗时 {{duration}} · 尝试 {{attempts}} 次"
		if fields["added"] != "" && fields["added"] != "0" {
			message += "\n订阅新增 {{added}} 条"
		}
	}
	return render(title), render(message)
}

type Channel struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	URL        string  `json:"url,omitempty"`
	URLRef     string  `json:"urlRef,omitempty"`
	Topic      string  `json:"topic,omitempty"`
	TopicRef   string  `json:"topicRef,omitempty"`
	SecretRef  string  `json:"secretRef,omitempty"`
	Group      string  `json:"group,omitempty"`
	Priority   int     `json:"priority,omitempty"`
	Header     string  `json:"header,omitempty"`
	Payload    string  `json:"payload,omitempty"`
	Network    Network `json:"network"`
	Credential string  `json:"-"`
	Endpoint   string  `json:"-"`
	TopicValue string  `json:"-"`
}

var topicName = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

func (c Channel) Validate() error {
	if !channelID.MatchString(c.ID) || len(strings.TrimSpace(c.Name)) == 0 || utf8.RuneCountInString(c.Name) > 60 || !ValidHeaderValue(c.Name) {
		return errors.New("通知渠道需要唯一标识和 1–60 字名称")
	}
	if err := c.Network.Validate(true); err != nil {
		return err
	}
	if c.URLRef != "" {
		if RefName(c.URLRef) == "" || c.URL != "" || c.Type != "webhook" {
			return errors.New("只有通用 Webhook 可以从密钥库取得完整地址")
		}
	} else if !validEndpoint(c.URL, "", false) {
		return errors.New("推送地址须为固定 HTTPS 地址，不能含查询或凭据。带签名的 Webhook 可选择地址密钥")
	}
	if c.SecretRef != "" && RefName(c.SecretRef) == "" {
		return errors.New("通知凭据仅接受密钥引用")
	}
	if c.Type != "ntfy" && (c.Topic != "" || c.TopicRef != "") || c.Type != "bark" && c.Group != "" || c.Type != "webhook" && (c.Header != "" || c.Payload != "") || c.Type != "gotify" && c.Type != "ntfy" && c.Priority != 0 {
		return errors.New("通知渠道含不适用的设置")
	}
	switch c.Type {
	case "ntfy":
		if (c.Topic == "") == (c.TopicRef == "") || c.Topic != "" && !topicName.MatchString(c.Topic) || c.TopicRef != "" && RefName(c.TopicRef) == "" || c.Priority < 0 || c.Priority > 5 {
			return errors.New("ntfy 需要主题名或主题密钥，优先级 0–5")
		}
	case "bark":
		if c.SecretRef == "" || len(c.Group) > 128 || !ValidHeaderValue(c.Group) || strings.ContainsAny(c.Group, "{}") {
			return errors.New("Bark 需要设备密钥及可选分组")
		}
	case "gotify":
		if c.SecretRef == "" || c.Priority < 0 || c.Priority > 10 {
			return errors.New("Gotify 需要应用令牌，优先级 0–10")
		}
	case "webhook":
		if c.Payload != "" {
			if _, err := c.WebhookPayload(nil); err != nil {
				return err
			}
		}
		if c.Header != "" && (c.SecretRef == "" || !validSigningHeader(strings.ToLower(c.Header))) {
			return errors.New("Webhook 密钥头无效或缺少对应密钥")
		}
	default:
		return errors.New("未知推送服务")
	}
	return nil
}

var webhookVar = regexp.MustCompile(`\{\{json:(title|message|content|status|task_id|run_id)\}\}`)

// WebhookPayload substitutes JSON string values once. Keys and surrounding
// object structure remain static; a task name cannot insert another field.
func (c Channel) WebhookPayload(values map[string]string) (json.RawMessage, error) {
	if len(c.Payload) > 8192 {
		return nil, errors.New("Webhook 模板最多 8 KiB")
	}
	matches := webhookVar.FindAllStringSubmatchIndex(c.Payload, 17)
	if len(matches) == 0 || len(matches) > 16 || strings.Contains(webhookVar.ReplaceAllString(c.Payload, ""), "{{") {
		return nil, errors.New("Webhook 模板需要 1–16 个受支持的 JSON 变量")
	}
	var out strings.Builder
	pos := 0
	for _, m := range matches {
		if strings.HasPrefix(strings.TrimSpace(c.Payload[m[1]:]), ":") {
			return nil, errors.New("Webhook 变量只能作为值使用，字段名需固定")
		}
		out.WriteString(c.Payload[pos:m[0]])
		value, _ := json.Marshal(values[c.Payload[m[2]:m[3]]])
		out.Write(value)
		pos = m[1]
	}
	out.WriteString(c.Payload[pos:])
	raw := []byte(out.String())
	doc, err := jsondata.Decode(raw)
	if _, ok := doc.(map[string]any); !ok || err != nil || len(raw) > 65536 {
		return nil, errors.New("Webhook 需要有效的 JSON 对象，展开后最多 64 KiB。请勿给变量加引号或重复字段")
	}
	return raw, nil
}

func (c Channel) Uses(key string) bool {
	for _, v := range []string{c.URLRef, c.TopicRef, c.SecretRef, c.Network.Proxy.SecretRef} {
		if RefName(v) == key {
			return true
		}
	}
	return false
}

func (c Channel) Bind(global Network, task *Network, get func(string) (string, bool)) (Channel, error) {
	fail := errors.New("推送地址、主题或渠道密钥无效")
	c.Network = c.Network.Resolve(global, task)
	n, e := c.Network.Bind(get)
	if e != nil {
		return c, e
	}
	c.Network = n
	c.Endpoint, c.TopicValue = c.URL, c.Topic
	if c.URLRef != "" {
		v, ok := get(RefName(c.URLRef))
		if !ok || len(v) > 4096 {
			return c, fail
		}
		u, e := CheckURL(v)
		if e != nil || u.Scheme != "https" || strings.ContainsAny(v, "{}") {
			return c, fail
		}
		c.Endpoint = v
	}
	if c.SecretRef != "" {
		v, ok := get(RefName(c.SecretRef))
		if !ok || v == "" || strings.TrimSpace(v) != v || !ValidHeaderValue(v) {
			return c, fail
		}
		c.Credential = v
	}
	if c.TopicRef != "" {
		v, ok := get(RefName(c.TopicRef))
		if !ok || !topicName.MatchString(v) {
			return c, fail
		}
		c.TopicValue = v
	}
	// Exact provider endpoints and self-hosted base paths are both supported.
	if c.Type != "webhook" {
		u, err := url.Parse(c.Endpoint)
		if err != nil {
			return c, fail
		}
		tail := map[string]string{"bark": "/push", "gotify": "/message", "ntfy": "/"}[c.Type]
		if c.Type != "ntfy" {
			u.Path = strings.TrimRight(u.Path, "/")
		}
		if !strings.HasSuffix(u.Path, tail) {
			u.Path += tail
		}
		u.RawPath = ""
		c.Endpoint = u.String()
	}
	return c, nil
}
