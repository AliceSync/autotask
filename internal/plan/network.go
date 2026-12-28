package plan

import (
	"errors"
	"mime"
	"net/http"
	"strings"
)

// Network actions combine a transport, optional authentication, a decoder
// and an output. Product-specific formats do not participate in scheduling.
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
	RangePolicy string `json:"rangePolicy,omitempty"`
	MinBytes    int64  `json:"minBytes,omitempty"`
	MediaType   string `json:"mediaType,omitempty"`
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
}

// Local processes opt in by supplying a network object, even if every
// field inherits the instance defaults. HTTP actions always use a route.
func (a Action) UsesNetwork() bool {
	return a.Request != nil || a.Program != nil && a.Network != nil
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

// DisplayType is for list filters and history. It is never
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
	if o := a.Output; o != nil {
		switch o.Type {
		case "file", "archive":
			if o.MaxMB == 0 {
				o.MaxMB = 64
				if o.Type == "archive" {
					o.MaxMB = 128
				}
			}
			if o.Connections > 1 && o.ChunkMB == 0 {
				o.ChunkMB = 4
			}
		case "inbox":
			// Imported requests and those created in the editor must have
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

func reservedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "range", "if-range", "if-modified-since", "if-unmodified-since", "if-none-match", "if-match", "accept-encoding":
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
	if o.MinBytes < 0 || o.MinBytes > int64(o.MaxMB)<<20 {
		return errors.New("文件最小字节数不能为负数或超过大小上限")
	}
	if o.MediaType != "" {
		mt, params, e := mime.ParseMediaType(o.MediaType)
		if e != nil || len(o.MediaType) > 160 || len(params) > 0 || !strings.EqualFold(mt, o.MediaType) || !strings.Contains(mt, "/") || strings.ContainsAny(mt, "*{}") {
			return errors.New("响应类型须为确切的媒体类型，例如 application/json")
		}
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
	if o.Replace || hasSecret(o.SaveAs) || o.Keep < 0 || o.Keep > 1000 || o.Keep == 1 {
		return errors.New("归档不接受覆盖或文件名引用密钥，保留份数为 0 或 2–1000")
	}
	if err := CheckArchiveName(o.SaveAs); err != nil {
		return err
	}
	for _, h := range r.Headers {
		if reservedHeader(h.Name) {
			return errors.New("版本归档需要整份原始响应，请移除范围、条件和编码请求头")
		}
	}
	return nil
}

func CheckArchiveName(name string) error {
	if name == "" {
		return nil
	}
	if strings.EqualFold(name, "receipt.json") || strings.EqualFold(name, "SHA256SUMS.txt") {
		return errors.New("归档文件名不能与回执或校验清单相同")
	}
	return CheckFilename(name)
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
