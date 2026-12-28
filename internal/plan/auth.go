package plan

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"autotask/internal/jsondata"
)

// A client identity belongs to the origin TLS connection only. Auxiliary
// network services never acquire it implicitly.
type Identity struct {
	CertRef string `json:"certRef"`
	KeyRef  string `json:"keyRef"`
	Cert    string `json:"-"`
	Key     string `json:"-"`
}
type Auth struct {
	Type            string    `json:"type"`
	Header          string    `json:"header,omitempty"`
	Placement       string    `json:"placement,omitempty"`
	Prefix          string    `json:"prefix,omitempty"`
	Username        string    `json:"username,omitempty"`
	Parameter       string    `json:"parameter,omitempty"`
	DigestAlgorithm string    `json:"digestAlgorithm,omitempty"`
	Signing         *Signing  `json:"signing,omitempty"`
	Exchange        *Exchange `json:"exchange,omitempty"`
	JWT             *JWT      `json:"jwt,omitempty"`
	AWS             *AWS      `json:"aws,omitempty"`
	SecretRef       string    `json:"secretRef"`
	Value           string    `json:"-"`
}

type Exchange struct {
	URL         string `json:"url"`
	Grant       string `json:"grant,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
	ClientAuth  string `json:"clientAuth,omitempty"`
	RefreshRef  string `json:"refreshRef,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Audience    string `json:"audience,omitempty"`
	Pointer     string `json:"pointer,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	Body        string `json:"body,omitempty"`
	Refresh     string `json:"-"`
}
type JWT struct {
	Algorithm string `json:"algorithm"`
	TTL       int    `json:"ttl"`
	KeyID     string `json:"keyId,omitempty"`
	Claims    string `json:"claims,omitempty"`
	Unique    bool   `json:"unique,omitempty"`
}
type AWS struct {
	AccessRef  string `json:"accessRef"`
	SessionRef string `json:"sessionRef,omitempty"`
	Region     string `json:"region"`
	Service    string `json:"service"`
	Access     string `json:"-"`
	Session    string `json:"-"`
}

func (auth Auth) clone() Auth {
	if auth.Signing != nil {
		v := *auth.Signing
		auth.Signing = &v
	}
	if auth.Exchange != nil {
		v := *auth.Exchange
		auth.Exchange = &v
	}
	if auth.JWT != nil {
		v := *auth.JWT
		auth.JWT = &v
	}
	if auth.AWS != nil {
		v := *auth.AWS
		auth.AWS = &v
	}
	return auth
}

// Placement is independent from the mechanism issuing a token.
func (b Auth) Target() string {
	switch b.Type {
	case "jwt", "exchange", "oauth2":
		if b.Placement != "" {
			return b.Placement
		}
		return "header"
	default:
		return b.Type
	}
}

func (b Auth) TokenHeader() (string, string) {
	if b.Header == "" && b.Prefix == "" {
		return "Authorization", "Bearer "
	}
	if b.Header == "" {
		return "Authorization", b.Prefix
	}
	return b.Header, b.Prefix
}

var serviceName = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,62}$")

func (a Action) CheckAuth() error {
	b, r := a.Auth, a.Request
	if id := a.Identity; id != nil {
		if r == nil || !strings.HasPrefix(r.URL, "https://") || RefName(id.CertRef) == "" || RefName(id.KeyRef) == "" {
			return errors.New("客户端证书需要 HTTPS 和证书、私钥两项 PEM 密钥引用")
		}
	}
	if b == nil {
		return nil
	}
	if r == nil || !strings.HasPrefix(r.URL, "https://") || RefName(b.SecretRef) == "" {
		return errors.New("认证必须使用 HTTPS 和密钥引用")
	}
	token := b.Type == "oauth2" || b.Type == "exchange" || b.Type == "jwt"
	target := b.Target()
	if !token && b.Placement != "" || token && target != "header" && target != "query" && target != "cookie" {
		return errors.New("JWT 和交换令牌可写入请求头、Cookie 或查询参数")
	}
	if (b.Signing != nil) != (b.Type == "hmac") || (b.Exchange != nil) != (b.Type == "oauth2" || b.Type == "exchange") || (b.JWT != nil) != (b.Type == "jwt") || (b.AWS != nil) != (b.Type == "aws4") ||
		b.Header != "" && target != "header" || b.Prefix != "" && (!token || target != "header") || b.Username != "" && b.Type != "basic" && b.Type != "digest" || b.Parameter != "" && target != "cookie" && target != "query" || b.DigestAlgorithm != "" && b.Type != "digest" {
		return errors.New("当前认证方式所需的参数缺失或混入了其他认证的字段")
	}
	if r.Follow && b.Type != "bearer" && b.Type != "header" && b.Type != "basic" && b.Type != "cookie" {
		return errors.New("签名、查询密钥、令牌交换和质询认证请关闭重定向")
	}
	names := []string{"Authorization"}
	if target == "header" {
		name := b.Header
		if token {
			name, _ = b.TokenHeader()
		}
		if !validSigningHeader(strings.ToLower(name)) || len(b.Prefix) > 128 || !ValidHeaderValue(b.Prefix) || strings.ContainsAny(b.Prefix, "{}\t") {
			return errors.New("认证头名或前缀无效，请勿覆盖传输控制字段")
		}
		names[0] = name
	}
	if target == "cookie" || target == "query" {
		if len(b.Parameter) > 128 || !headerRE.MatchString(b.Parameter) || strings.ContainsAny(b.Parameter, "#%&+?=") {
			return errors.New("Cookie 或查询参数名必须是有效的固定名称")
		}
		if target == "cookie" {
			names[0] = "Cookie"
		} else {
			names = nil
			if u, e := url.Parse(r.URL); e == nil && u.Query().Has(b.Parameter) {
				return errors.New("查询密钥与 URL 参数重名")
			}
		}
	}
	switch b.Type {
	case "header", "bearer", "query", "cookie":
	case "basic", "digest":
		if len(b.Username) > 256 || strings.ContainsAny(b.Username, ":{}\t") || !ValidHeaderValue(b.Username) {
			return errors.New("用户名最长 256 字节，不能含冒号、控制字符或模板")
		}
		switch b.DigestAlgorithm {
		case "", "sha256", "sha512-256", "md5":
		default:
			return errors.New("Digest 算法无效")
		}
	case "hmac":
		if _, e := b.Signing.Compile(); e != nil {
			return e
		}
		names = []string{b.Signing.TimestampHeader, b.Signing.NonceHeader, b.Signing.SignatureHeader}
	case "oauth2", "exchange":
		if err := b.Exchange.validate(b.Type); err != nil {
			return err
		}
	case "jwt":
		if err := b.JWT.validate(); err != nil {
			return err
		}
	case "aws4":
		cfg := b.AWS
		if !serviceName.MatchString(cfg.Region) || !serviceName.MatchString(cfg.Service) || RefName(cfg.AccessRef) == "" || cfg.SessionRef != "" && RefName(cfg.SessionRef) == "" {
			return errors.New("SigV4 需要有效的服务、区域、访问密钥 ID 和可选的会话令牌引用")
		}
		names = append(names, "X-Amz-Date", "X-Amz-Content-Sha256", "X-Amz-Security-Token")
	default:
		return errors.New("未知认证方式")
	}
	for _, h := range r.Headers {
		for _, name := range names {
			if name != "" && strings.EqualFold(h.Name, name) {
				return errors.New("自定义请求头与自动认证头重名，请移除重复的头")
			}
		}
	}
	return nil
}

func (x Exchange) validate(kind string) error {
	u, e := CheckURL(x.URL)
	if e != nil || u.Scheme != "https" || strings.ContainsAny(x.URL, "{}") || u.RawQuery != "" || u.ForceQuery || len(x.URL) > 2048 {
		return errors.New("令牌端点需要固定 HTTPS 地址，不允许查询串、变量或嵌入凭据")
	}
	if p := x.Pointer; p != "" {
		if len(p) > 512 || p[0] != '/' || !ValidHeaderValue(p) || strings.Count(p, "/") > 32 || strings.ContainsAny(p, "{}") || strings.Contains(strings.NewReplacer("~0", "", "~1", "").Replace(p), "~") {
			return errors.New("令牌字段需要 JSON Pointer，如 /access_token 或 /data/token")
		}
	}
	if kind == "exchange" {
		if x.Grant != "" || x.ClientID != "" || x.Scope != "" || x.Audience != "" || x.RefreshRef != "" || x.ClientAuth != "" {
			return errors.New("自定义令牌交换不接受 OAuth 参数")
		}
		if x.ContentType != "application/json" && x.ContentType != "application/x-www-form-urlencoded" {
			return errors.New("令牌交换只发送 JSON 或表单")
		}
		if x.Body == "{{secret}}" {
			return nil
		}
		varName := "{{json:secret}}"
		if x.ContentType != "application/json" {
			varName = "{{url:secret}}"
		}
		if len(x.Body) > 16384 || strings.Count(x.Body, varName) != 1 || strings.Contains(strings.Replace(x.Body, varName, "", 1), "{{") {
			return errors.New("交换正文需要一处 " + varName + "，也可用 {{secret}} 发送密钥库中的完整正文")
		}
		if x.ContentType == "application/json" {
			if _, err := jsondata.Decode([]byte(strings.Replace(x.Body, varName, "\"sample\"", 1))); err != nil {
				return errors.New("交换正文的 JSON 无效或有重名字段，请不要给变量再加引号")
			}
		} else if _, err := url.ParseQuery(strings.Replace(x.Body, varName, "sample", 1)); err != nil {
			return errors.New("交换正文的表单编码无效")
		}
		return nil
	}
	if x.ContentType != "" || x.Body != "" || x.ClientID == "" || len(x.ClientID) > 512 || len(x.Scope) > 2048 || len(x.Audience) > 2048 {
		return errors.New("请填写 OAuth 客户端 ID 并检查范围、受众与附加字段")
	}
	for _, s := range []string{x.ClientID, x.Scope, x.Audience} {
		if !ValidHeaderValue(s) || strings.ContainsAny(s, "{}") {
			return errors.New("OAuth 客户端参数需要固定的单行文本")
		}
	}
	if x.ClientAuth != "" && x.ClientAuth != "basic" && x.ClientAuth != "body" && x.ClientAuth != "none" {
		return errors.New("未知的 OAuth 客户端认证方法")
	}
	switch x.Grant {
	case "client_credentials":
		if x.RefreshRef != "" || x.ClientAuth == "none" {
			return errors.New("客户端凭据授权需要客户端密钥，不接受刷新令牌")
		}
	case "refresh_token":
		if x.ClientAuth == "none" {
			if x.RefreshRef != "" {
				return errors.New("公共客户端只需将主密钥设置为刷新令牌")
			}
		} else if RefName(x.RefreshRef) == "" {
			return errors.New("请指定刷新令牌密钥")
		}
	default:
		return errors.New("请选择客户端凭据或刷新令牌授权")
	}
	return nil
}

func (j JWT) validate() error {
	switch j.Algorithm {
	case "HS256", "HS384", "HS512", "RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA":
	default:
		return errors.New("请选择支持的 JWT 签名算法")
	}
	if j.TTL < 1 || j.TTL > 86400 || len(j.KeyID) > 256 || !ValidHeaderValue(j.KeyID) || strings.ContainsAny(j.KeyID, "{}") || len(j.Claims) > 8192 || strings.Contains(j.Claims, "{{") {
		return errors.New("JWT 有效期为 1–86400 秒，附加声明最多 8 KiB，不可引用密钥或模板")
	}
	if j.Claims != "" {
		raw, err := jsondata.Decode([]byte(j.Claims))
		claims, ok := raw.(map[string]any)
		if err != nil || !ok {
			return errors.New("JWT 声明必须是一个 JSON 对象")
		}
		_, iat := claims["iat"]
		_, exp := claims["exp"]
		_, jti := claims["jti"]
		if iat || exp || j.Unique && jti {
			return errors.New("请移除 JWT 中自动生成的 iat、exp 或 jti")
		}
	}
	return nil
}
