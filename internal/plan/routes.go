package plan

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// A route is resolved once on submission, not inferred from environment
// variables. Proxy and resolver choices are deliberately independent.
type Network struct {
	Proxy Proxy    `json:"proxy"`
	DNS   Resolver `json:"dns"`
}
type Proxy struct {
	Mode       string `json:"mode,omitempty"`
	URL        string `json:"url,omitempty"`
	Bootstrap  string `json:"bootstrap,omitempty"`
	SecretRef  string `json:"secretRef,omitempty"`
	Credential string `json:"-"`
}
type Resolver struct {
	Mode      string `json:"mode,omitempty"`
	URL       string `json:"url,omitempty"`
	Bootstrap string `json:"bootstrap,omitempty"`
	Family    string `json:"family,omitempty"`
}

func (n Network) Resolve(global Network, task *Network) Network {
	defaults := Network{Proxy: Proxy{Mode: "direct"}, DNS: Resolver{Mode: "system"}}
	if global.Proxy.Mode == "custom" {
		defaults.Proxy = global.Proxy
	}
	if global.DNS.Mode == "doh" {
		defaults.DNS = global.DNS
	}
	if n.Proxy.Mode == "global" || n.Proxy.Mode == "" || n.Proxy.Mode == "inherit" {
		if n.Proxy.Mode != "global" && task != nil {
			n.Proxy = task.Proxy
		} else {
			n.Proxy = defaults.Proxy
		}
	}
	if n.DNS.Mode == "global" || n.DNS.Mode == "" || n.DNS.Mode == "inherit" {
		if n.DNS.Mode != "global" && task != nil {
			n.DNS = task.DNS
		} else {
			n.DNS = defaults.DNS
		}
	}
	return n
}

func RefName(v string) string {
	if strings.HasPrefix(v, "{{secret.") && onlySecret(v) {
		return v[9 : len(v)-2]
	}
	return ""
}
func (n Network) Bind(keys func(string) (string, bool)) (Network, error) {
	if ref := RefName(n.Proxy.SecretRef); ref != "" {
		if keys == nil {
			return n, errors.New("缺少代理凭据")
		}
		value, ok := keys(ref)
		user, pass, found := strings.Cut(value, ":")
		if !ok || !found || len(user) == 0 || len(user) > 255 || len(pass) == 0 || len(pass) > 255 || !ValidHeaderValue(value) {
			return n, errors.New("代理密钥须为 用户名:密码 ，各 1–255 字节")
		}
		n.Proxy.Credential = value
	}
	return n, nil
}
func validEndpoint(raw, bootstrap string, proxy bool) bool {
	if len(raw) > 2048 || strings.ContainsAny(raw, "#?{}\\ \t\r\n") || !ValidHeaderValue(raw) {
		return false
	}
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" || strings.ContainsAny(u.Host, "%") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		port, e := strconv.Atoi(p)
		if e != nil || port < 1 || port > 65535 {
			return false
		}
	}
	if bootstrap != "" {
		ip, e := netip.ParseAddr(bootstrap)
		if e != nil || ip.Zone() != "" {
			return false
		}
		if host, e := netip.ParseAddr(u.Hostname()); e == nil && host != ip {
			return false
		}
	}
	if proxy {
		return (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "socks5") && (u.Path == "" || u.Path == "/") && u.RawPath == ""
	}
	return u.Scheme == "https" && !strings.ContainsAny(u.Path, "{}\n\r\t")
}
func (n Network) Validate(channel bool) error {
	p := n.Proxy
	switch p.Mode {
	case "", "inherit", "direct", "global":
		if p.Mode == "global" && !channel || p != (Proxy{Mode: p.Mode}) {
			return errors.New("仅自定义代理可指定代理地址、引导 IP 或凭据")
		}
	case "custom":
		if !validEndpoint(p.URL, p.Bootstrap, true) {
			return errors.New("代理地址须为 http://、https:// 或 socks5:// 主机及可选端口，请勿嵌入凭据、查询或路径。引导 IP 需为纯 IP")
		}
		if p.SecretRef != "" && RefName(p.SecretRef) == "" {
			return errors.New("代理认证仅接受密钥引用")
		}
	default:
		return errors.New("代理模式无效")
	}
	d := n.DNS
	switch d.Mode {
	case "", "inherit", "system", "global":
		if d.Mode == "global" && !channel || d != (Resolver{Mode: d.Mode}) {
			return errors.New("只有 DoH 模式可以配置解析地址、引导 IP 和地址类型")
		}
	case "doh":
		if !validEndpoint(d.URL, d.Bootstrap, false) || d.Family != "" && d.Family != "auto" && d.Family != "ipv4" && d.Family != "ipv6" {
			return errors.New("DoH 需要固定 HTTPS 地址、有效的地址类型及可选的引导 IP，不允许凭据或查询串")
		}
	default:
		return errors.New("DNS 模式无效")
	}
	return nil
}
