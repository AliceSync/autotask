// Package capture parses *data*. It intentionally has no process, filesystem,
// JavaScript engine, HTTP client or shell integration.
package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"autotask/internal/plan"
)

type Draft struct {
	Format       string       `json:"format"`
	Request      plan.Request `json:"request"`
	Warnings     []string     `json:"warnings"`
	Removed      []string     `json:"removed"`
	BackupServer string       `json:"backupServer,omitempty"`
}
type Batch struct {
	Drafts  []Draft `json:"drafts"`
	Ignored int     `json:"ignored"`
}

const MaxInput = 8 << 20

func Parse(src string) (Batch, error) {
	if len(src) > MaxInput || !utf8.ValidString(src) || strings.ContainsRune(src, 0) {
		return Batch{}, errors.New("导入内容应为 UTF-8 文本，最多 8 MiB")
	}
	src = strings.TrimLeft(strings.TrimPrefix(src, "\ufeff"), " \r\n\t")
	if src == "" {
		return Batch{}, errors.New("请粘贴请求或选择文件")
	}
	var d Draft
	var err error
	switch {
	case strings.HasPrefix(src, "{"):
		return har(src)
	case strings.HasPrefix(src, "curl ") || strings.HasPrefix(src, "curl.exe ") || strings.HasPrefix(src, "curl\t"):
		d, err = curl(src)
	case strings.HasPrefix(src, "fetch(") || strings.HasPrefix(src, "await fetch(") || strings.HasPrefix(src, "window.fetch("):
		d, err = fetch(src)
	default:
		d, err = raw(src)
	}
	if err != nil {
		return Batch{}, err
	}
	if err = d.sanitize(); err != nil {
		return Batch{}, err
	}
	return Batch{Drafts: []Draft{d}}, nil
}
func (d *Draft) warn(msg string) {
	if len(d.Warnings) < 16 && !slices.Contains(d.Warnings, msg) {
		d.Warnings = append(d.Warnings, msg)
	}
}
func (d *Draft) remove(name string) {
	if !slices.Contains(d.Removed, name) {
		d.Removed = append(d.Removed, name)
	}
}
func (d *Draft) addHeader(line string) error {
	k, v, ok := strings.Cut(line, ":")
	if !ok || k == "" || len(k) > 256 || len(d.Request.Headers) >= 256 {
		return errors.New("无法识别请求头，或头部过多")
	}
	d.Request.Headers = append(d.Request.Headers, plan.Header{Name: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
	return nil
}
func (d *Draft) hasHeader(name string) bool {
	return slices.ContainsFunc(d.Request.Headers, func(h plan.Header) bool { return strings.EqualFold(h.Name, name) })
}

var sensitiveKey = regexp.MustCompile(`(?i)(^key$|^auth$|^sid$|^sig$|^jwt$|^code$|^pwd$|access.?key|api.?key|token|secret|session|passw|authorization|cookie|credential|signature|csrf|xsrf|private.?key)`)
var template = regexp.MustCompile(`\{\{[^{}\r\n]{1,100}\}\}`)

func safeText(src string) string { return template.ReplaceAllString(src, "[template removed]") }

func scrubObject(v any, depth int) (bool, error) {
	if depth > 64 {
		return false, errors.New("JSON 嵌套过深")
	}
	changed := false
	switch obj := v.(type) {
	case map[string]any:
		for k, item := range obj {
			if sensitiveKey.MatchString(k) {
				obj[k] = "REDACTED"
				changed = true
				continue
			}
			ok, e := scrubObject(item, depth+1)
			if e != nil {
				return false, e
			}
			changed = changed || ok
		}
	case []any:
		for _, item := range obj {
			ok, e := scrubObject(item, depth+1)
			if e != nil {
				return false, e
			}
			changed = changed || ok
		}
	}
	return changed, nil
}
func scrubValues(raw string) (string, bool) {
	if raw == "" {
		return raw, false
	}
	fields := strings.Split(raw, "&")
	changed := false
	for i, p := range fields {
		k, _, ok := strings.Cut(p, "=")
		key, _ := url.QueryUnescape(k)
		if ok && sensitiveKey.MatchString(key) {
			fields[i] = k + "=REDACTED"
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	return strings.Join(fields, "&"), true
}
func (d *Draft) sanitize() error {
	r := &d.Request
	r.Method = strings.ToUpper(strings.TrimSpace(r.Method))
	if r.Method == "" {
		r.Method = "GET"
	}
	switch r.Method {
	case "GET", "HEAD", "POST", "PATCH", "DELETE", "PUT", "OPTIONS":
	default:
		return errors.New("不支持此请求方法")
	}
	if len(r.URL) > 16384 || len(r.Headers) > 256 {
		return errors.New("请求地址过长或请求头过多")
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return errors.New("无法识别 HTTP 地址")
	}
	if u.User != nil {
		u.User = nil
		d.warn("已移除 URL 中的用户名和密码")
	}
	u.Fragment = ""
	if raw, ok := scrubValues(u.RawQuery); ok {
		u.RawQuery = raw
		d.warn("已遮盖 URL 中可能的凭据，请复核查询参数")
	}
	r.URL = u.String()
	if _, err := plan.CheckURL(r.URL); err != nil {
		return err
	}
	if template.MatchString(r.URL) {
		return errors.New("导入地址含有动态变量，请先替换为固定地址")
	}
	// A recorded signature is single-use. Offer only the fixed service
	// address to an explicitly selected, disabled backup template.
	if r.Method == "GET" && r.Body == "" && strings.HasSuffix(r.URL, "/api/backup") && u.RawQuery == "" && !u.ForceQuery &&
		d.hasHeader("X-Backup-Nonce") && d.hasHeader("X-Backup-Timestamp") && d.hasHeader("X-Backup-Signature") {
		if base, e := plan.BackupRoot(r.URL); e == nil {
			d.BackupServer = base
			d.warn("识别到 Bitwarden-go 备份请求。签名仅用一次，请用密文备份模板并重新选择自己的密钥")
		}
	}
	var clean []plan.Header
	for _, h := range r.Headers {
		h.Name = strings.TrimSpace(h.Name)
		if len(h.Name) > 256 || plan.ForbiddenHeader(h.Name) || !plan.ValidHeaderValue(h.Value) {
			d.warn("已忽略 Host、长度、连接控制或非法请求头")
			continue
		}
		if strings.EqualFold(h.Name, "X-Backup-Timestamp") || strings.EqualFold(h.Name, "X-Backup-Nonce") || strings.EqualFold(h.Name, "X-Backup-Signature") {
			d.warn("已移除备份时间戳、随机数和签名，不可重放")
			continue
		}
		if plan.SensitiveHeader(h.Name) {
			d.remove(h.Name)
			continue
		}
		if strings.EqualFold(h.Name, "Accept-Encoding") {
			d.warn("已忽略 Accept-Encoding，将使用未压缩响应")
			continue
		}
		if template.MatchString(h.Value) {
			h.Value = safeText(h.Value)
			d.warn("已移除导入内容中的动态模板")
		}
		if strings.EqualFold(h.Name, "Referer") {
			if refer, e := url.Parse(h.Value); e == nil {
				refer.User = nil
				refer.RawQuery = ""
				refer.Fragment = ""
				h.Value = refer.String()
			} else {
				continue
			}
		}
		clean = append(clean, h)
	}
	r.Headers = clean
	if len(d.Removed) > 0 {
		d.warn("已移除敏感头。需要时请在编辑器中手动添加密钥引用")
	}
	if len(r.Body) > 524288 {
		return errors.New("请求正文超过 512 KiB")
	}
	if template.MatchString(r.Body) {
		r.Body = safeText(r.Body)
		d.warn("已移除导入内容中的动态模板")
	}
	if len(r.Body) > 0 {
		if strings.Count(r.Body, "&") > 8192 {
			return errors.New("正文包含过多表单字段")
		}
		if json.Valid([]byte(r.Body)) {
			var obj any
			dec := json.NewDecoder(strings.NewReader(r.Body))
			dec.UseNumber()
			if err := dec.Decode(&obj); err != nil {
				return errors.New("无法读取 JSON 正文")
			}
			changed, err := scrubObject(obj, 0)
			if err != nil {
				return err
			}
			if changed {
				b, _ := json.Marshal(obj)
				r.Body = safeText(string(b))
				d.warn("已将 JSON 中可能的敏感字段替换为 REDACTED")
			}
		} else if body, changed := scrubValues(r.Body); changed {
			r.Body = body
			d.warn("已遮盖表单中可能的凭据")
		}
		d.warn("保存前请检查正文、路径和自定义字段中是否仍含隐私数据")
	}
	total := 0
	for _, h := range r.Headers {
		total += len(h.Name) + len(h.Value)
	}
	if len(r.Headers) > 128 || total > 65536 {
		return errors.New("可用请求头超过 128 行或 64 KiB")
	}
	return nil
}

// boundedList only receives already validated JSON. Limit allocations *before*
// materializing slices, even when a short input contains many tiny entries.
func boundedList[T any](raw json.RawMessage, limit int) ([]T, bool) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if opener, err := dec.Token(); err != nil || opener != json.Delim('[') {
		return nil, false
	}
	var list []T
	for dec.More() {
		var item T
		if len(list) >= limit || dec.Decode(&item) != nil {
			return nil, false
		}
		list = append(list, item)
	}
	return list, true
}

type harRequest struct {
	Method  string          `json:"method"`
	URL     string          `json:"url"`
	Headers json.RawMessage `json:"headers"`
	Cookies json.RawMessage `json:"cookies"`
	Post    struct {
		Text   string          `json:"text"`
		Mime   string          `json:"mimeType"`
		Params json.RawMessage `json:"params"`
	} `json:"postData"`
}

func (r harRequest) draft() (Draft, bool) {
	if r.URL == "" || len(r.Post.Text) > 512<<10 {
		return Draft{}, false
	}
	headers, ok := boundedList[plan.Header](r.Headers, 256)
	if !ok {
		return Draft{}, false
	}
	d := Draft{Format: "HAR", Request: plan.Request{URL: r.URL, Method: r.Method, Headers: headers, Body: r.Post.Text}}
	if len(r.Cookies) > 0 && !bytes.Equal(r.Cookies, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(r.Cookies))
		if token, err := dec.Token(); err != nil || token != json.Delim('[') {
			return Draft{}, false
		}
		if dec.More() {
			d.remove("Cookie")
		}
	}
	if r.Post.Mime != "" && !d.hasHeader("Content-Type") {
		d.Request.Headers = append(d.Request.Headers, plan.Header{Name: "Content-Type", Value: r.Post.Mime})
	}
	if d.Request.Body == "" && len(r.Post.Params) > 0 {
		params, ok := boundedList[struct{ Name, Value string }](r.Post.Params, 8193)
		if !ok {
			return Draft{}, false
		}
		if strings.HasPrefix(r.Post.Mime, "application/x-www-form-urlencoded") {
			v := url.Values{}
			for _, p := range params {
				v.Add(p.Name, p.Value)
			}
			d.Request.Body = v.Encode()
		} else if len(params) > 0 {
			d.warn("未导入文件或多段表单，请手动复核正文")
		}
	}
	if d.sanitize() != nil {
		return Draft{}, false
	}
	return d, true
}

func har(src string) (Batch, error) {
	invalid := errors.New("HAR 文件格式不正确")
	var root struct {
		Log struct {
			Entries json.RawMessage `json:"entries"`
		} `json:"log"`
		Request harRequest `json:"request"`
	}
	if err := json.Unmarshal([]byte(src), &root); err != nil {
		return Batch{}, invalid
	}
	var batch Batch
	add := func(r harRequest) {
		if len(batch.Drafts) < 100 {
			if d, ok := r.draft(); ok {
				batch.Drafts = append(batch.Drafts, d)
				return
			}
		}
		batch.Ignored++
	}
	// Walk the validated array one request at a time. The HAR response bodies
	// are never decoded into Go values or included in the parsed drafts.
	if entries := root.Log.Entries; len(entries) > 0 && !bytes.Equal(entries, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(entries))
		if opener, err := dec.Token(); err != nil || opener != json.Delim('[') {
			return Batch{}, invalid
		}
		var ignored json.RawMessage
		for dec.More() {
			if len(batch.Drafts) >= 100 {
				// Reuse a single buffer to count the remaining entries.
				if dec.Decode(&ignored) != nil {
					return Batch{}, invalid
				}
				batch.Ignored++
				continue
			}
			var entry struct {
				Request harRequest `json:"request"`
			}
			if dec.Decode(&entry) != nil {
				return Batch{}, invalid
			}
			add(entry.Request)
		}
	}
	if len(batch.Drafts) == 0 && batch.Ignored == 0 && root.Request.URL != "" {
		add(root.Request)
	}
	if len(batch.Drafts) == 0 {
		return Batch{}, errors.New("未在 HAR 中找到可用的 HTTP 请求")
	}
	return batch, nil
}

// Chrome and Firefox's Copy as fetch use a quoted URL and JSON-compatible
// options. Parse this narrow grammar as JSON, never as executable JavaScript.
func fetch(src string) (Draft, error) {
	d := Draft{Format: "Fetch"}
	_, args, _ := strings.Cut(strings.TrimSpace(src), "(")
	args = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(args), ";"))
	invalid := errors.New("仅支持浏览器复制的 fetch 请求，网址及选项应为标准 JSON，不执行 JavaScript")
	if !strings.HasSuffix(args, ")") {
		return d, invalid
	}
	rawArgs := []byte("[" + strings.TrimSuffix(args, ")") + "]")
	if !json.Valid(rawArgs) {
		return d, invalid
	}
	v, ok := boundedList[json.RawMessage](rawArgs, 2)
	if !ok || len(v) < 1 || json.Unmarshal(v[0], &d.Request.URL) != nil {
		return d, invalid
	}
	if len(v) == 1 {
		return d, nil
	}
	var options struct {
		Method      string          `json:"method"`
		Body        *string         `json:"body"`
		Headers     json.RawMessage `json:"headers"`
		Credentials string          `json:"credentials"`
		Referrer    string          `json:"referrer"`
	}
	if json.Unmarshal(v[1], &options) != nil {
		return d, invalid
	}
	d.Request.Method = options.Method
	if options.Body != nil {
		d.Request.Body = *options.Body
	}
	if len(options.Headers) > 0 && !bytes.Equal(options.Headers, []byte("null")) {
		if bytes.HasPrefix(bytes.TrimSpace(options.Headers), []byte("[")) {
			pairs, valid := boundedList[json.RawMessage](options.Headers, 256)
			if !valid {
				return d, invalid
			}
			for _, raw := range pairs {
				p, valid := boundedList[string](raw, 2)
				if !valid || len(p) != 2 {
					return d, invalid
				}
				d.Request.Headers = append(d.Request.Headers, plan.Header{Name: p[0], Value: p[1]})
			}
		} else {
			dec := json.NewDecoder(bytes.NewReader(options.Headers))
			if token, err := dec.Token(); err != nil || token != json.Delim('{') {
				return d, invalid
			}
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				k, valid := key.(string)
				var val string
				if err != nil || !valid || len(seen) >= 256 || seen[k] || dec.Decode(&val) != nil {
					return d, invalid
				}
				seen[k] = true
				d.Request.Headers = append(d.Request.Headers, plan.Header{Name: k, Value: val})
			}
			slices.SortFunc(d.Request.Headers, func(a, b plan.Header) int { return strings.Compare(a.Name, b.Name) })
		}
	}
	if options.Referrer != "" && !d.hasHeader("Referer") {
		d.Request.Headers = append(d.Request.Headers, plan.Header{Name: "Referer", Value: options.Referrer})
	}
	if options.Credentials == "include" {
		d.warn("未读取浏览器 Cookie 或会话")
	}
	return d, nil
}

func raw(src string) (Draft, error) {
	d := Draft{Format: "HTTP"}
	var head, body string
	if a, b := strings.Index(src, "\r\n\r\n"), strings.Index(src, "\n\n"); a >= 0 && (b < 0 || a < b) {
		head, body, _ = strings.Cut(src, "\r\n\r\n")
	} else {
		head, body, _ = strings.Cut(src, "\n\n")
	}
	lines := strings.SplitN(strings.TrimSpace(strings.ReplaceAll(head, "\r\n", "\n")), "\n", 259)
	if len(lines) > 258 {
		return d, errors.New("原始 HTTP 请求头过多")
	}
	var host, target, scheme string
	if !strings.HasPrefix(lines[0], ":") {
		var first []string
		for field := range strings.FieldsSeq(lines[0]) {
			first = append(first, field)
			if len(first) > 3 {
				break
			}
		}
		if len(first) != 3 || !strings.HasPrefix(first[2], "HTTP/") {
			return d, errors.New("无法识别。请粘贴 cURL、HAR、Copy as fetch 或原始 HTTP 请求")
		}
		d.Request.Method, target = first[0], first[1]
		lines = lines[1:]
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, ":") {
			k, v, ok := strings.Cut(line[1:], ":")
			if !ok {
				return d, errors.New("伪头部格式无效")
			}
			v = strings.TrimSpace(v)
			switch k {
			case "scheme":
				scheme = v
			case "authority":
				host = v
			case "method":
				d.Request.Method = v
			case "path":
				target = v
			}
			continue
		}
		name, value, _ := strings.Cut(line, ":")
		if strings.EqualFold(name, "Host") {
			if host != "" && host != strings.TrimSpace(value) {
				return d, errors.New("Host 冲突")
			}
			host = strings.TrimSpace(value)
			continue
		}
		if err := d.addHeader(line); err != nil {
			return d, err
		}
	}
	if d.Request.Method == "" || target == "" {
		return d, errors.New("缺少 HTTP 方法或路径")
	}
	if strings.HasPrefix(target, "/") {
		if host == "" {
			return d, errors.New("相对路径需要 Host 或 :authority")
		}
		if scheme == "" {
			scheme = "https"
			d.warn("请求中没有协议，已暂用 HTTPS，请核对")
		}
		target = fmt.Sprintf("%s://%s%s", scheme, host, target)
	}
	d.Request.URL = target
	d.Request.Body = body
	return d, nil
}
