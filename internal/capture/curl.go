package capture

import (
	"errors"
	"net/url"
	"strings"

	"autotask/internal/plan"
)

// Windows browser copies use caret escapes around quotes, punctuation
// and continued lines. Normalize only that form, without any expansion.
func cmdQuotes(src string) string {
	if !(strings.HasPrefix(src, "curl ^\"") || strings.HasPrefix(src, "curl.exe ^\"") || strings.Contains(src, " ^\"") && strings.Contains(src, "^\n")) {
		return src
	}
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); i++ {
		if src[i] == '^' && i+1 < len(src) {
			next := src[i+1]
			if next == '\n' {
				b.WriteByte(' ')
				i++
				continue
			}
			if strings.ContainsRune("\"^&|<>()%{}[]!", rune(next)) {
				b.WriteByte(next)
				i++
				continue
			}
		}
		b.WriteByte(src[i])
	}
	return b.String()
}

// words recognizes a subset of the quoting used by browser copy commands.
// It does not support expansions, substitutions, redirections or pipelines.
func words(src string) ([]string, error) {
	src = cmdQuotes(strings.ReplaceAll(src, "\r\n", "\n"))
	var out []string
	var buf strings.Builder
	var quote byte
	started, ended, ansi := false, false, false
	finish := func() {
		if started {
			out = append(out, buf.String())
			buf.Reset()
			started = false
		}
	}
	reject := errors.New("只接受单条静态 cURL 请求，不支持管道、重定向、变量替换或附加命令")
	for i := 0; i < len(src); i++ {
		c := src[i]
		if len(out) > 1024 {
			return nil, errors.New("cURL 参数过多")
		}
		if quote == 0 && (c == ' ' || c == '\n' || c == '\t' || c == '\r') {
			finish()
			if c == '\n' && len(out) > 0 {
				ended = true
			}
			continue
		}
		if ended {
			return nil, reject
		}
		if quote == 0 && c == '^' && i+1 < len(src) && src[i+1] == '\n' {
			i++
			continue
		}
		if quote == 0 && c == '$' && i+1 < len(src) && src[i+1] == '\'' {
			quote = '\''
			ansi = true
			started = true
			i++
			continue
		}
		if quote == 0 && (c == '\'' || c == '"') {
			quote = c
			started = true
			continue
		}
		if quote != 0 && c == quote {
			quote = 0
			ansi = false
			continue
		}
		if c == '\\' && (quote != '\'' || ansi) {
			i++
			if i >= len(src) {
				return nil, reject
			}
			x := src[i]
			if x == '\n' {
				continue
			}
			if ansi {
				switch x {
				case 't':
					x = '\t'
				case 'n':
					x = '\n'
				case 'r':
					x = '\r'
				case '\\', '\'', '"':
				default:
					return nil, errors.New("cURL 包含未支持的转义方式")
				}
			} else if quote == '"' && !strings.ContainsRune("\\\"$"+string(rune(96)), rune(x)) {
				buf.WriteByte('\\')
			}
			buf.WriteByte(x)
			started = true
			continue
		}
		if quote != '\'' && (c == 96 || (c == '$' && i+1 < len(src) && (src[i+1] == '(' || src[i+1] == '{'))) {
			return nil, reject
		}
		if quote == 0 && strings.ContainsRune(";&|<>()$", rune(c)) {
			return nil, reject
		}
		started = true
		buf.WriteByte(c)
	}
	if quote != 0 {
		return nil, errors.New("cURL 引号未闭合")
	}
	finish()
	return out, nil
}

func curl(src string) (Draft, error) {
	d := Draft{Format: "cURL"}
	tokens, err := words(src)
	if err != nil {
		return d, err
	}
	if len(tokens) < 2 || (tokens[0] != "curl" && tokens[0] != "curl.exe") {
		return d, errors.New("请粘贴完整 cURL 请求")
	}
	r := &d.Request
	var parts []string
	var asQuery, asJSON bool
	noFile := errors.New("不读取 cURL 中引用的文件或标准输入，请直接粘贴内容")
	for i := 1; i < len(tokens); i++ {
		key := tokens[i]
		val := ""
		inline := false
		if strings.HasPrefix(key, "--") {
			key, val, inline = strings.Cut(key, "=")
		} else if len(key) > 2 && key[0] == '-' && strings.ContainsRune("XHAbuder", rune(key[1])) {
			key, val, inline = key[:2], key[2:], true
		}
		if len(key) > 2 && key[0] == '-' && strings.Trim(key[1:], "sSLkigv") == "" && !inline {
			if strings.ContainsRune(key, 'k') {
				d.warn("已忽略跳过证书验证的选项")
			}
			if strings.ContainsRune(key, 'L') {
				d.warn("未自动开启重定向，可编辑为仅跟随同源")
			}
			continue
		}
		switch key {
		case "-G", "--get", "-I", "--head", "-L", "--location", "--compressed", "-s", "--silent", "-S", "--show-error", "-sS", "-i", "--include", "-v", "--verbose", "--globoff", "-g", "-k", "--insecure", "--http1.1", "--http2", "--path-as-is":
			if inline {
				return d, errors.New("无效的 cURL 选项")
			}
			switch key {
			case "-G", "--get":
				asQuery = true
			case "-I", "--head":
				r.Method = "HEAD"
			case "-k", "--insecure":
				d.warn("已忽略跳过证书验证的选项")
			case "-L", "--location":
				d.warn("未自动开启重定向，可编辑为仅跟随同源")
			}
			continue
		case "-H", "--header", "--url", "-X", "--request", "--data-raw", "--data-binary", "--data-urlencode", "--data", "-d", "--json", "-A", "--user-agent", "-e", "--referer", "-b", "--cookie", "-u", "--user", "--oauth2-bearer", "-r", "--range", "--max-time", "--connect-timeout", "--retry":
			if !inline {
				i++
				if i >= len(tokens) {
					return d, errors.New("cURL 选项缺少值")
				}
				val = tokens[i]
			}
		default:
			if strings.HasPrefix(key, "-") {
				return d, errors.New("包含未支持的 cURL 选项，请移除后重试。只导入地址、方法、普通头和静态正文")
			}
			val = key
			key = "--url"
		}
		switch key {
		case "--url":
			if r.URL != "" {
				return d, errors.New("一次只导入一个 URL")
			}
			r.URL = val
		case "-X", "--request":
			r.Method = val
		case "-H", "--header":
			if strings.HasPrefix(val, "@") {
				return d, noFile
			}
			if err = d.addHeader(val); err != nil {
				return d, err
			}
		case "-A", "--user-agent":
			r.Headers = append(r.Headers, plan.Header{Name: "User-Agent", Value: val})
		case "-e", "--referer":
			r.Headers = append(r.Headers, plan.Header{Name: "Referer", Value: val})
		case "-r", "--range":
			r.Headers = append(r.Headers, plan.Header{Name: "Range", Value: "bytes=" + val})
		case "-b", "--cookie":
			d.remove("Cookie")
		case "-u", "--user", "--oauth2-bearer":
			d.remove("Authorization")
		case "--max-time", "--connect-timeout", "--retry":
			d.warn("请在运行策略中重新确认超时和重试")
		default:
			if key != "--data-raw" && strings.HasPrefix(val, "@") {
				return d, noFile
			}
			if key == "--json" {
				asJSON = true
			}
			if key == "--data-urlencode" {
				name, v, ok := strings.Cut(val, "=")
				if !ok {
					if strings.Contains(val, "@") {
						return d, noFile
					}
					val = url.QueryEscape(val)
				} else {
					val = name + "=" + url.QueryEscape(v)
				}
			}
			parts = append(parts, val)
		}
	}
	if len(parts) > 0 {
		data := strings.Join(parts, "&")
		if asQuery {
			if strings.Contains(r.URL, "?") {
				r.URL += "&" + data
			} else {
				r.URL += "?" + data
			}
		} else {
			r.Body = data
			if r.Method == "" {
				r.Method = "POST"
			}
			if !d.hasHeader("Content-Type") {
				mime := "application/x-www-form-urlencoded"
				if asJSON {
					mime = "application/json"
				}
				r.Headers = append(r.Headers, plan.Header{Name: "Content-Type", Value: mime})
			}
			if asJSON && !d.hasHeader("Accept") {
				r.Headers = append(r.Headers, plan.Header{Name: "Accept", Value: "application/json"})
			}
		}
	}
	return d, nil
}
