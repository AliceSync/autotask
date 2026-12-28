package plan

import (
	"errors"
	"net/http"
	"path"
	"strings"
)

// Network actions combine a transport, optional authentication, a decoder
// and an output. Product-specific formats do not participate in scheduling.
type Auth struct {
	Type      string `json:"type"`
	Header    string `json:"header,omitempty"`
	SecretRef string `json:"secretRef"`
	Value     string `json:"-"`
}

type Processor struct {
	Type       string `json:"type"`
	Items      string `json:"items,omitempty"`
	ID         string `json:"id,omitempty"`
	Title      string `json:"title,omitempty"`
	URL        string `json:"url,omitempty"`
	Published  string `json:"published,omitempty"`
	Attachment string `json:"attachment,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type Output struct {
	Type        string `json:"type"`
	SaveAs      string `json:"saveAs,omitempty"`
	MaxMB       int    `json:"maxMB,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Replace     bool   `json:"replace,omitempty"`
	Connections int    `json:"connections,omitempty"`
	ChunkMB     int    `json:"chunkMB,omitempty"`
	PartRetries int    `json:"partRetries,omitempty"`
	Resume      bool   `json:"resume,omitempty"`
	Keep        int    `json:"keep,omitempty"`
	Include     string `json:"include,omitempty"`
	Exclude     string `json:"exclude,omitempty"`
	Baseline    bool   `json:"baseline,omitempty"`
	FirstLimit  int    `json:"firstLimit,omitempty"`
}

// Transfer joins the validated request and file settings at execution time.
type Transfer struct {
	Request
	Output
	Signed bool
}

func (a Action) Destination() string {
	if a.Type != "http" {
		return ""
	}
	if a.Output == nil {
		return "response"
	}
	return a.Output.Type
}
func (a Action) IsFile() bool  { d := a.Destination(); return d == "file" || d == "archive" }
func (a Action) IsInbox() bool { return a.Destination() == "inbox" }
func (a Action) Signed() bool  { return a.Auth != nil && a.Auth.Type == "bitwarden-go" }

// DisplayType preserves the existing list filters and history. It is never
// used to choose a network executor.
func (a Action) DisplayType() string {
	if a.IsFile() {
		return "download"
	}
	if a.IsInbox() {
		return "subscription"
	}
	return a.Type
}

func (a *Action) networkDefaults() {
	if a.Type != "http" {
		return
	}
	if a.Auth != nil && a.Auth.Header != "" {
		a.Auth.Header = http.CanonicalHeaderKey(strings.TrimSpace(a.Auth.Header))
	}
	if a.Signed() && a.Request != nil && a.Request.Expect == "" {
		a.Request.Expect = "200"
	}
	if o := a.Output; o != nil {
		switch o.Type {
		case "file":
			if o.MaxMB == 0 {
				o.MaxMB = 64
			}
			if o.Connections > 1 && o.ChunkMB == 0 {
				o.ChunkMB = 4
			}
		case "archive":
			if o.MaxMB == 0 {
				o.MaxMB = 128
			}
		case "inbox":
			// Requests imported through v2 or created in the editor must have
			// identical wire defaults. A label change must not reset a cursor.
			if r := a.Request; r != nil && (r.Expect == "" || r.Expect == "200-299") {
				r.Expect = "200"
			}
			if o.FirstLimit == 0 {
				o.FirstLimit = 20
			}
		}
	}
}

func BackupRoot(raw string) (string, error) {
	if !strings.HasSuffix(raw, "/api/backup") {
		return "", errors.New("签名认证仅支持固定的 HTTPS /api/backup 地址")
	}
	root := strings.TrimSuffix(raw, "/api/backup")
	u, err := CheckURL(root)
	if err != nil || !strings.HasPrefix(root, "https://") || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(root, "{}\\") || u.RawPath != "" ||
		(u.Path != "" && path.Clean(u.Path) != u.Path) || strings.HasSuffix(root, "/") || strings.HasSuffix(root, "/api/backup") || strings.HasSuffix(root, "/api/time") {
		return "", errors.New("签名服务须为固定 HTTPS 地址，不允许凭据、查询参数或动态路径")
	}
	return root, nil
}

func (a Action) CheckAuth() error {
	b, r := a.Auth, a.Request
	if b == nil {
		return nil
	}
	if r == nil || !strings.HasPrefix(r.URL, "https://") || !strings.HasPrefix(b.SecretRef, "{{secret.") || !onlySecret(b.SecretRef) {
		return errors.New("认证必须使用 HTTPS 和单个密钥引用")
	}
	if b.Type != "header" && b.Header != "" {
		return errors.New("当前认证方式不接受自定义头名")
	}
	name := "Authorization"
	switch b.Type {
	case "header":
		name = b.Header
		if len(name) > 128 || ForbiddenHeader(name) || reservedHeader(name) || strings.EqualFold(name, "Referer") || strings.EqualFold(name, "Origin") {
			return errors.New("请选择普通认证头，不能覆盖连接、来源或传输设置")
		}
	case "bearer":
	case "bitwarden-go":
		if _, err := BackupRoot(r.URL); err != nil {
			return err
		}
		if !a.IsFile() || r.Method != "GET" || r.Body != "" || r.Follow || len(r.Headers) > 0 || r.TLS != "standard" || r.Expect != "200" || a.Output.Connections > 1 || a.Output.Resume {
			return errors.New("签名备份需要标准 TLS、无正文 GET、状态码 200 和单连接文件输出，不允许附加请求头或跳转")
		}
		return nil
	default:
		return errors.New("未知认证方式")
	}
	for _, h := range r.Headers {
		if strings.EqualFold(h.Name, name) {
			return errors.New("请移除和认证配置同名的请求头")
		}
	}
	return nil
}

func reservedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "range", "if-range", "if-modified-since", "if-unmodified-since", "if-none-match", "if-match", "accept-encoding", "x-backup-signature", "x-backup-timestamp", "x-backup-nonce":
		return true
	}
	return false
}

func (s Spec) validateNetwork() error {
	a, r := s.Action, s.Action.Request
	if err := r.validate(); err != nil {
		return err
	}
	if err := a.CheckAuth(); err != nil {
		return err
	}
	if a.Signed() && s.Trigger.Type == "interval" && s.Trigger.Every < 10 {
		return errors.New("签名备份间隔不能短于 10 秒")
	}
	if !a.IsInbox() && a.Processor != nil {
		return errors.New("条目解析器需要搭配订阅收件箱")
	}
	if a.Output == nil {
		return nil
	}
	o := *a.Output
	if a.IsInbox() {
		return a.ValidateCollection()
	}
	if o.Include != "" || o.Exclude != "" || o.Baseline || o.FirstLimit != 0 {
		return errors.New("当前输出不接受订阅选项")
	}
	if o.Type == "response" {
		if o != (Output{Type: "response"}) {
			return errors.New("检查响应不接受文件设置")
		}
		return nil
	}
	if !a.IsFile() {
		return errors.New("未知响应输出方式")
	}
	if r.Method == "HEAD" || r.Preview || r.Contains != "" || o.MaxMB < 1 || o.MaxMB > 4096 || (o.SHA256 != "" && !hashRE.MatchString(o.SHA256)) {
		return errors.New("文件输出要求非 HEAD、1–4096 MiB 上限和可选的 64 位 SHA-256，不接受响应预览或文本断言")
	}
	if err := (Transfer{Request: *r, Output: o}).ValidateParts(); err != nil {
		return err
	}
	if o.Type == "file" {
		if o.Keep != 0 || o.SaveAs == "" || hasSecret(o.SaveAs) {
			return errors.New("文件名不能为空或引用密钥。按份数保留请选版本归档")
		}
		return nil
	}
	if o.SaveAs != "" || o.Replace || o.Connections > 1 || o.Keep < 0 || o.Keep > 1000 || o.Keep == 1 {
		return errors.New("版本归档使用单连接和独立目录，保留份数为 0 或 2–1000")
	}
	for _, h := range r.Headers {
		if reservedHeader(h.Name) {
			return errors.New("版本归档需要整份原始响应，请移除范围、条件和编码请求头")
		}
	}
	return nil
}

func (a Action) ValidateCollection() error {
	r, p, o := a.Request, a.Processor, a.Output
	if !a.IsInbox() || p == nil || r == nil || r.Method != "GET" || r.Body != "" || r.Preview || r.Contains != "" || (r.Expect != "200" && r.Expect != "200-299") {
		return errors.New("订阅需要无正文 GET、条目解析器和收件箱，响应状态由订阅管理")
	}
	if *o != (Output{Type: "inbox", Include: o.Include, Exclude: o.Exclude, Baseline: o.Baseline, FirstLimit: o.FirstLimit}) || o.FirstLimit < 1 || o.FirstLimit > 200 {
		return errors.New("收件箱不接受文件设置，首次收录数量为 1–200")
	}
	for _, h := range r.Headers {
		if reservedHeader(h.Name) {
			return errors.New("订阅自动管理条件请求和接收编码，请移除冲突的请求头")
		}
	}
	for _, filter := range []string{o.Include, o.Exclude} {
		if len(filter) > 2048 || strings.Count(filter, "\n") >= 32 || hasSecret(filter) || strings.ContainsRune(filter, 0) {
			return errors.New("每组关键词最多 32 行、2 KiB，不能使用密钥")
		}
	}
	switch p.Type {
	case "feed":
		if *p != (Processor{Type: "feed"}) {
			return errors.New("标准订阅格式会自动识别字段，请移除自定义映射")
		}
	case "json-list":
		if p.Title == "" {
			return errors.New("自定义 JSON 列表必须指定标题路径")
		}
		for _, ptr := range []string{p.Items, p.Title, p.URL, p.ID, p.Published, p.Summary, p.Attachment} {
			if ptr != "" {
				if err := ValidatePointer(ptr); err != nil {
					return err
				}
			}
		}
	default:
		return errors.New("请选择标准订阅或 JSON 列表解析器")
	}
	return nil
}
