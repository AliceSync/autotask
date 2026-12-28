package plan

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const DefinitionFormat = "autotask/v3"

type Definition struct {
	Format string `json:"format"`
	Task   Spec   `json:"task"`
}

type Spec struct {
	Notify  *Notify           `json:"notify,omitempty"`
	Name    string            `json:"name"`
	Notes   string            `json:"notes,omitempty"`
	Enabled bool              `json:"enabled"`
	Trigger Trigger           `json:"trigger"`
	Params  map[string]string `json:"params,omitempty"`
	Action  Action            `json:"action"`
	Policy  Policy            `json:"policy"`
}
type Action struct {
	Identity  *Identity  `json:"identity,omitempty"`
	Network   *Network   `json:"network,omitempty"`
	Type      string     `json:"type"`
	Request   *Request   `json:"request,omitempty"`
	Program   *Program   `json:"program,omitempty"`
	Auth      *Auth      `json:"auth,omitempty"`
	Processor *Processor `json:"processor,omitempty"`
	Output    *Output    `json:"output,omitempty"`
	Event     *Event     `json:"event,omitempty"`
}
type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type Request struct {
	Method        string   `json:"method"`
	URL           string   `json:"url"`
	Headers       []Header `json:"headers,omitempty"`
	Body          string   `json:"body,omitempty"`
	TLS           string   `json:"tls,omitempty"`
	Expect        string   `json:"expect,omitempty"`
	Contains      string   `json:"contains,omitempty"`
	Preview       bool     `json:"preview,omitempty"`
	Follow        bool     `json:"follow,omitempty"`
	TaskID        string   `json:"-"`
	RunID         string   `json:"-"`
	Extract       string   `json:"-"`
	CredentialRef string   `json:"-"`
	ArchiveScope  string   `json:"-"`
}
type Program struct {
	Path      string   `json:"path"`
	Args      []string `json:"args,omitempty"`
	Script    string   `json:"script,omitempty"`
	Dir       string   `json:"dir,omitempty"`
	Stdin     string   `json:"stdin,omitempty"`
	LogOutput bool     `json:"logOutput,omitempty"`
}
type Event struct {
	Name string `json:"name"`
	Data string `json:"data,omitempty"`
}
type Policy struct {
	Timeout      int    `json:"timeout"`
	Retries      int    `json:"retries,omitempty"`
	Backoff      int    `json:"backoff,omitempty"`
	SuccessEvent string `json:"successEvent,omitempty"`
	SuccessData  string `json:"successData,omitempty"`
	JSONPointer  string `json:"jsonPointer,omitempty"`
	OnlyOnChange bool   `json:"onlyOnChange,omitempty"`
	FailureEvent string `json:"failureEvent,omitempty"`
}
type Task struct {
	Spec
	ID       string     `json:"id"`
	Revision int        `json:"revision"`
	Created  time.Time  `json:"created"`
	Updated  time.Time  `json:"updated"`
	Next     *time.Time `json:"next,omitempty"`
}

type Capabilities struct {
	LocalProxy bool `json:"localProxy"`
	Exec       bool `json:"exec"`
	Private    bool `json:"private"`
	UTLS       bool `json:"utls"`
}

var (
	eventRE        = regexp.MustCompile(`^[a-zA-Z0-9_\p{Han}][a-zA-Z0-9_.\p{Han}-]{0,63}$`)
	keyRE          = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,47}$`)
	headerRE       = regexp.MustCompile("^[!#$%&'*+.^_" + string(rune(96)) + "|~0-9a-zA-Z-]+$")
	hashRE         = regexp.MustCompile(`^[A-Fa-f0-9]{64}$`)
	secretHeaderRE = regexp.MustCompile(`(?i)(authorization|cookie|api[-_]?key|token|secret|session|password|signature|credential|auth[-_]?key|access[-_]?key|(?:^|[-_])auth(?:$|[-_])|csrf|xsrf)`)
)

func ValidEvent(s string) bool      { return eventRE.MatchString(s) }
func ValidKey(s string) bool        { return keyRE.MatchString(s) }
func SensitiveHeader(s string) bool { return secretHeaderRE.MatchString(s) }
func ForbiddenHeader(name string) bool {
	switch strings.ToLower(name) {
	case "host", "content-length", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection", "transfer-encoding", "upgrade", "te", "trailer", "http2-settings":
		return true
	}
	return !headerRE.MatchString(name)
}
func ValidHeaderValue(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return (r < ' ' && r != '\t') || r == 127 }) < 0
}

// Clone isolates the definition owned by a caller from a scheduled snapshot.
func (s Spec) Clone() Spec {
	s.Params = maps.Clone(s.Params)
	s.Notify = s.Notify.Clone()
	if s.Action.Identity != nil {
		v := *s.Action.Identity
		s.Action.Identity = &v
	}
	if s.Action.Network != nil {
		n := *s.Action.Network
		s.Action.Network = &n
	}
	s.Trigger.Days = slices.Clone(s.Trigger.Days)
	if s.Action.Request != nil {
		r := *s.Action.Request
		r.Headers = slices.Clone(r.Headers)
		s.Action.Request = &r
	}
	if s.Action.Program != nil {
		p := *s.Action.Program
		p.Args = slices.Clone(p.Args)
		s.Action.Program = &p
	}
	if s.Action.Auth != nil {
		v := s.Action.Auth.clone()
		s.Action.Auth = &v
	}
	if s.Action.Processor != nil {
		v := *s.Action.Processor
		s.Action.Processor = &v
	}
	if s.Action.Output != nil {
		v := *s.Action.Output
		s.Action.Output = &v
	}
	if s.Action.Event != nil {
		v := *s.Action.Event
		s.Action.Event = &v
	}
	return s
}

func (s *Spec) Defaults() {
	s.Name = strings.TrimSpace(s.Name)
	if s.Trigger.Type == "" {
		s.Trigger.Type = "manual"
	}
	if s.Policy.Timeout == 0 {
		s.Policy.Timeout = 60
	}
	if s.Policy.Backoff == 0 {
		s.Policy.Backoff = 3
	}
	s.Action.networkDefaults()
	if r := s.Action.Request; r != nil {
		r.Method = strings.ToUpper(strings.TrimSpace(r.Method))
		if r.Method == "" {
			r.Method = "GET"
		}
		r.URL = strings.TrimSpace(r.URL)
		if r.TLS == "" {
			r.TLS = "standard"
		}
		if r.Expect == "" {
			r.Expect = "200-299"
		}
		for i, h := range r.Headers {
			r.Headers[i].Name = http.CanonicalHeaderKey(strings.TrimSpace(h.Name))
		}
	}
}
func (s Spec) Validate() error {
	if s.Name == "" || utf8.RuneCountInString(s.Name) > 100 || !ValidHeaderValue(s.Name) {
		return errors.New("任务名称需要 1 至 100 个字符，不能换行")
	}
	if len(s.Notes) > 4096 {
		return errors.New("说明过长")
	}
	t := s.Trigger
	if _, err := t.Parse(); err != nil {
		return err
	}
	if t.Type == "manual" && s.Enabled {
		return errors.New("手动任务不需要开启自动执行")
	}
	if len(s.Params) > 64 {
		return errors.New("最多支持 64 个参数")
	}
	for k, v := range s.Params {
		if !ValidKey(k) || Builtin(k) || len(v) > 16384 || strings.ContainsRune(v, 0) {
			return errors.New("参数名称无效、与内置变量重复或参数值过长")
		}
	}
	p := s.Policy
	if p.Timeout < 1 || p.Timeout > 86400 || p.Retries < 0 || p.Retries > 5 || p.Backoff < 1 || p.Backoff > 3600 {
		return errors.New("单次超时应为 1–86400 秒，重试 0–5 次，退避基数 1–3600 秒")
	}
	for _, e := range []string{p.SuccessEvent, p.FailureEvent} {
		if e != "" && !ValidEvent(e) {
			return errors.New("后续事件名无效")
		}
	}
	a := s.Action
	var count int
	for _, ok := range []bool{a.Event != nil, a.Request != nil, a.Program != nil} {
		if ok {
			count++
		}
	}
	if count != 1 {
		return errors.New("每项任务需要且只允许一种操作")
	}
	if a.Type != "http" && (a.Identity != nil || a.Auth != nil || a.Processor != nil || a.Output != nil) {
		return errors.New("只有 HTTP 动作可配置认证、条目解析器和网络输出")
	}
	if a.Network != nil {
		if !a.UsesNetwork() {
			return errors.New("只有 HTTP、指令和脚本可选用任务网络")
		}
		if err := a.Network.Validate(false); err != nil {
			return err
		}
	}
	if err := s.Notify.Validate(false); err != nil {
		return err
	}
	if err := s.checkHandoff(); err != nil {
		return err
	}
	switch a.Type {
	case "event":
		if a.Event == nil || !ValidEvent(a.Event.Name) || len(a.Event.Data) > 16384 {
			return errors.New("事件名无效或数据超过 16 KiB")
		}
		if hasSecret(a.Event.Data) {
			return errors.New("事件数据不能引用密钥")
		}
	case "command", "script":
		v := a.Program
		if v == nil || !strings.HasPrefix(v.Path, "/") || strings.Contains(v.Path, "{{") || !ValidHeaderValue(v.Path) || len(v.Path) > 4096 {
			return errors.New("请使用程序或解释器的固定绝对路径")
		}
		if v.Dir != "" && (!strings.HasPrefix(v.Dir, "/") || strings.Contains(v.Dir, "{{") || !ValidHeaderValue(v.Dir)) {
			return errors.New("工作目录需要固定绝对路径")
		}
		if a.Type == "script" {
			if !slices.Contains([]string{"sh", "bash", "dash", "zsh", "ksh", "python", "python3"}, filepath.Base(v.Path)) {
				return errors.New("暂不支持此脚本解释器，请选择 sh、dash、bash、zsh、ksh、python 或 python3")
			}
			if strings.TrimSpace(v.Script) == "" || len(v.Script) > 131072 || strings.ContainsRune(v.Script, 0) {
				return errors.New("请填写有效脚本，最多 128 KiB")
			}
			if tokenRE.MatchString(v.Script) {
				return errors.New("脚本代码禁止变量替换，请通过独立参数或标准输入传值")
			}
		} else if v.Script != "" {
			return errors.New("指令不接受脚本字段")
		}
		if len(v.Args) > 128 || len(v.Stdin) > 131072 {
			return errors.New("指令参数或输入过长")
		}
		for _, arg := range v.Args {
			if len(arg) > 16384 || strings.ContainsRune(arg, 0) || hasSecret(arg) {
				return errors.New("参数过长、含空字节或引用了密钥，请用标准输入传递密钥")
			}
		}
	case "http":
		if a.Request == nil {
			return errors.New("缺少 HTTP 配置")
		}
		if err := s.validateNetwork(); err != nil {
			return err
		}
	default:
		return errors.New("不支持的操作类型")
	}
	_, err := s.Render(Variables{Time: time.Unix(1735689600, 0), RunID: "preview", TaskID: "preview", Secrets: func(string) (string, bool) { return "sample", true }})
	return err
}

// Ready checks runtime permissions separately so that a disabled draft can
// be stored even when a feature is unavailable in the current process.
func (s Spec) Ready(c Capabilities, has func(string) bool) error {
	if s.Action.Program != nil && !c.Exec {
		return errors.New("本机执行已关闭，可在「实例设置」开启本机指令与脚本")
	}
	if r := s.Action.Request; r != nil && r.TLS != "standard" && !c.UTLS {
		return errors.New("浏览器 TLS 未启用，请在 uTLS 版的「实例设置」中开启或选择标准 TLS")
	}
	for _, key := range s.SecretNames() {
		if !has(key) {
			return fmt.Errorf("请先在密钥管理中添加 %s", key)
		}
	}
	return nil
}

func (r Request) validate() error {
	switch r.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		return errors.New("不支持此 HTTP 方法")
	}
	if len(r.URL) > 16384 || len(r.Body) > 524288 || len(r.Headers) > 128 || len(r.Contains) > 4096 {
		return errors.New("请求地址、请求体、头部或断言超过限制")
	}
	if _, err := MatchStatus(r.Expect, 200); err != nil {
		return err
	}
	switch r.TLS {
	case "standard", "chrome", "firefox", "safari":
	default:
		return errors.New("未知的 TLS 配置")
	}
	scheme, rest, ok := strings.Cut(r.URL, "://")
	authority := strings.FieldsFunc(rest, func(c rune) bool { return c == '/' || c == '?' || c == '#' })
	if !ok || (scheme != "http" && scheme != "https") || len(authority) == 0 || strings.Contains(authority[0], "{{") || hasSecret(r.URL) || strings.ContainsAny(r.URL, "\r\n\t #") {
		return errors.New("URL 需要固定的 http(s) 主机，不能含密钥、空格或片段")
	}
	if scheme == "http" && r.TLS != "standard" {
		return errors.New("uTLS 只适用于 HTTPS 地址")
	}
	total := 0
	for _, h := range r.Headers {
		total += len(h.Name) + len(h.Value)
		if ForbiddenHeader(h.Name) || !ValidHeaderValue(h.Value) || total > 65536 {
			return errors.New("请求头非法、受传输层管理或总长度超过 64 KiB")
		}
		if SensitiveHeader(h.Name) && !onlySecret(h.Value) {
			return fmt.Errorf("%s 需要使用密钥引用，例如 {{secret.TOKEN}}", h.Name)
		}
		if scheme == "http" && hasSecret(h.Value) {
			return errors.New("密钥仅允许通过 HTTPS 发送")
		}
	}
	if scheme == "http" && hasSecret(r.Body) {
		return errors.New("密钥仅允许通过 HTTPS 发送")
	}
	if hasSecret(r.Contains) {
		return errors.New("断言中不能使用密钥")
	}
	return nil
}

func CheckURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(raw, "\r\n\t #") || strings.Contains(u.Hostname(), "%") || len(raw) > 32768 {
		return nil, errors.New("HTTP 地址无效，不能嵌入用户凭据或片段")
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 {
			return nil, errors.New("端口无效")
		}
	}
	return u, nil
}
func CheckFilename(name string) error {
	if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\:*?\"<>|") || strings.TrimSpace(name) != name || !ValidHeaderValue(name) || len(name) > 240 {
		return errors.New("下载文件名不能为路径、隐藏文件或包含特殊字符，最长 240 字节")
	}
	return nil
}
func MatchStatus(expression string, code int) (bool, error) {
	ok := false
	invalid := errors.New("状态码条件无效，可填写 200-299,304")
	if len(expression) > 200 {
		return false, invalid
	}
	for _, part := range strings.Split(expression, ",") {
		start, end, both := strings.Cut(strings.TrimSpace(part), "-")
		if !both {
			end = start
		}
		a, err := strconv.Atoi(start)
		b, e := strconv.Atoi(end)
		if err != nil || e != nil || len(start) != 3 || len(end) != 3 || a < 100 || b > 599 || a > b {
			return false, invalid
		}
		if code >= a && code <= b {
			ok = true
		}
	}
	return ok, nil
}
