package plan

import (
	"errors"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"
)

// Signing describes public protocol parameters. Values interpolated into the
// message never pass through the task template engine. The key is kept in Auth.
type Signing struct {
	Algorithm       string `json:"algorithm"`
	KeyEncoding     string `json:"keyEncoding"`
	Encoding        string `json:"encoding"`
	Message         string `json:"message"`
	SignatureHeader string `json:"signatureHeader"`
	SignatureValue  string `json:"signatureValue,omitempty"`
	TimestampHeader string `json:"timestampHeader,omitempty"`
	TimestampFormat string `json:"timestampFormat,omitempty"`
	NonceHeader     string `json:"nonceHeader,omitempty"`
	NonceFormat     string `json:"nonceFormat,omitempty"`
	ClockPath       string `json:"clockPath,omitempty"`
	ClockPointer    string `json:"clockPointer,omitempty"`
	ClockUnit       string `json:"clockUnit,omitempty"`
}

// SigningProfiles is also the source of the editor presets. A saved task
// contains the complete rule, so changing defaults cannot alter a running job.
func SigningProfiles() map[string]Signing {
	return map[string]Signing{
		"api": {
			Algorithm: "sha256", KeyEncoding: "text", Encoding: "hex",
			Message:         "{{timestamp}}\n{{nonce}}\n{{method}}\n{{target}}\n{{body_sha256}}",
			SignatureHeader: "X-Signature", TimestampHeader: "X-Timestamp", TimestampFormat: "unix",
			NonceHeader: "X-Nonce", NonceFormat: "hex",
		},
		"webhook": {
			Algorithm: "sha256", KeyEncoding: "text", Encoding: "hex",
			Message: "{{timestamp}}.{{body}}", SignatureHeader: "X-Signature", SignatureValue: "sha256={{signature}}",
			TimestampHeader: "X-Timestamp", TimestampFormat: "unix",
		},
		"combined": {
			Algorithm: "sha256", KeyEncoding: "text", Encoding: "hex",
			Message: "{{timestamp}}.{{body}}", SignatureHeader: "X-Webhook-Signature",
			SignatureValue: "t={{timestamp}},v1={{signature}}", TimestampFormat: "unix",
		},
	}
}

type SignPart struct{ Literal, Token string }

func (s Signing) Compile() ([]SignPart, error) {
	if len(s.Message) == 0 || len(s.Message) > 4096 || !utf8.ValidString(s.Message) ||
		strings.IndexFunc(s.Message, func(r rune) bool { return r < 32 && r != '\n' && r != '\t' || r == 127 }) >= 0 {
		return nil, errors.New("签名原文须为 1–4096 字节的文本，只允许 LF 换行和制表符")
	}
	var parts []SignPart
	seen := map[string]int{}
	rest := s.Message
	for n := 0; ; n++ {
		text, next, ok := strings.Cut(rest, "{{")
		if strings.Contains(text, "}}") {
			return nil, errors.New("签名原文中有未配对的双括号")
		}
		if text != "" {
			parts = append(parts, SignPart{Literal: text})
		}
		if !ok {
			break
		}
		if n >= 32 {
			return nil, errors.New("签名原文最多 32 个变量")
		}
		name, tail, closed := strings.Cut(next, "}}")
		if !closed {
			return nil, errors.New("签名原文缺少结束双括号")
		}
		switch name {
		case "timestamp", "nonce", "method", "host", "path", "query", "target", "body", "body_sha256", "content_type", "range":
		default:
			return nil, errors.New("签名原文只接受列表中的签名变量，不能嵌入密钥、任务变量或表达式")
		}
		seen[name]++
		parts = append(parts, SignPart{Token: name})
		rest = tail
	}
	if len(seen) == 0 || seen["body"] > 1 {
		return nil, errors.New("签名原文至少需要一个变量，原始正文只能使用一次")
	}
	switch s.Algorithm {
	case "sha256", "sha384", "sha512":
	default:
		return nil, errors.New("签名算法请选择 HMAC-SHA256、SHA384 或 SHA512")
	}
	switch s.KeyEncoding {
	case "text", "hex", "base64":
	default:
		return nil, errors.New("签名密钥编码请选择文本、Hex 或 Base64")
	}
	switch s.Encoding {
	case "hex", "hex-upper", "base64", "base64url":
	default:
		return nil, errors.New("签名结果请选择小写 Hex、大写 Hex、Base64 或无填充 Base64URL")
	}
	value := s.SignatureValue
	if value == "" {
		value = "{{signature}}"
	}
	if len(value) > 512 || strings.TrimSpace(value) != value || strings.IndexFunc(value, func(r rune) bool { return r < 32 || r > 126 }) >= 0 ||
		strings.Count(value, "{{signature}}") != 1 || strings.Count(value, "{{timestamp}}") > 1 || strings.Count(value, "{{nonce}}") > 1 {
		return nil, errors.New("签名头值应包含一次 {{signature}}，只允许可打印 ASCII，最多 512 字节，首尾不能有空格")
	}
	plain := strings.NewReplacer("{{signature}}", "", "{{timestamp}}", "", "{{nonce}}", "").Replace(value)
	if strings.ContainsAny(plain, "{}") {
		return nil, errors.New("签名头值只允许 {{signature}}、{{timestamp}} 和 {{nonce}}")
	}
	combinedTime, combinedNonce := strings.Contains(value, "{{timestamp}}"), strings.Contains(value, "{{nonce}}")
	if seen["timestamp"] > 0 {
		if (s.TimestampHeader == "" && !combinedTime) || (s.TimestampFormat != "unix" && s.TimestampFormat != "unix_ms" && s.TimestampFormat != "rfc3339") {
			return nil, errors.New("使用 {{timestamp}} 时请设置时间格式，并填写独立头名或合并到签名头值")
		}
	} else if s.TimestampHeader != "" || s.TimestampFormat != "" || s.ClockPath != "" || combinedTime {
		return nil, errors.New("请把 {{timestamp}} 加入签名原文或移除时间相关配置")
	}
	if seen["nonce"] > 0 {
		if (s.NonceHeader == "" && !combinedNonce) || (s.NonceFormat != "hex" && s.NonceFormat != "base64url" && s.NonceFormat != "uuid") {
			return nil, errors.New("使用 {{nonce}} 时请设置随机数格式，并填写独立头名或合并到签名头值")
		}
	} else if s.NonceHeader != "" || s.NonceFormat != "" || combinedNonce {
		return nil, errors.New("请把 {{nonce}} 加入签名原文或移除随机数配置")
	}
	if s.ClockPath != "" {
		if err := checkClockPath(s.ClockPath); err != nil {
			return nil, err
		}
		if ValidatePointer(s.ClockPointer) != nil || strings.Contains(s.ClockPointer, "{{") || (s.ClockUnit != "s" && s.ClockUnit != "ms") {
			return nil, errors.New("对时需要有效的 JSON Pointer 和时间单位（秒或毫秒）")
		}
	} else if s.ClockPointer != "" || s.ClockUnit != "" {
		return nil, errors.New("本机时间不接受对时字段或单位")
	}
	headers := map[string]bool{}
	for i, h := range []string{s.SignatureHeader, s.TimestampHeader, s.NonceHeader} {
		if h == "" && i != 0 {
			continue
		}
		k := strings.ToLower(h)
		if !validSigningHeader(k) || headers[k] || i != 0 && k == "authorization" {
			return nil, errors.New("签名、时间与随机数头须有效、互不重复，不得覆盖传输设置")
		}
		headers[k] = true
	}
	return parts, nil
}

func validSigningHeader(name string) bool {
	if len(name) > 128 || ForbiddenHeader(name) || strings.HasPrefix(name, "if-") || strings.HasPrefix(name, "content-") || strings.HasPrefix(name, "proxy-") || strings.HasPrefix(name, "sec-") {
		return false
	}
	switch name {
	case "range", "expect", "accept", "accept-encoding", "origin", "referer", "cache-control", "cookie", "user-agent", "via", "forwarded", "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto":
		return false
	}
	return true
}

func checkClockPath(p string) error {
	if len(p) > 512 || p == "" || p == "/" || path.Clean(p) != p || p == ".." || p == "." || strings.HasPrefix(p, "../") || strings.Contains(p, "//") ||
		strings.IndexFunc(p, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/-_.~", r))
		}) >= 0 {
		return errors.New("对时限同源固定路径，如 /api/time 或 time，不能含跳转、查询、转义或变量")
	}
	return nil
}

// ClockURL deliberately drops the main request's query, credentials and fragment.
func (s Signing) ClockURL(target *url.URL) (string, error) {
	if err := checkClockPath(s.ClockPath); err != nil {
		return "", err
	}
	if target == nil || target.Scheme != "https" || target.Host == "" || target.User != nil || target.Opaque != "" {
		return "", errors.New("对时仅支持同源 HTTPS")
	}
	u := target.ResolveReference(&url.URL{Path: s.ClockPath})
	if u.Scheme != target.Scheme || u.Host != target.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RequestURI() == target.EscapedPath() {
		return "", errors.New("请指定独立的同源 HTTPS 对时地址")
	}
	return u.String(), nil
}
