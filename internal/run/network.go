package run

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	errNetwork  = errors.New("目标地址受网络策略限制，私网和回环需要 -allow-private，链路本地等地址始终禁止")
	errRedirect = errors.New("已阻止跨源重定向或超过 5 次重定向")
	errProtocol = errors.New("不支持协商出的协议")
)

// Local interfaces, documentation ranges, transition and special-use
// networks are never considered public outbound destinations.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}
var publicV6 = netip.MustParsePrefix("2000::/3")

func permitted(ip netip.Addr, private bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() {
		return private
	}
	if !ip.IsGlobalUnicast() || (ip.Is6() && !publicV6.Contains(ip)) {
		return false
	}
	for _, network := range special {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve once, validate the entire answer set, then connect to a numeric IP.
// Never inherit a proxy from the process environment.
func (r Runner) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errNetwork
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errNetwork
	}
	for _, ip := range ips {
		if !permitted(ip, r.AllowPrivate) {
			return nil, errNetwork
		}
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		var conn net.Conn
		conn, err = d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

func (r Runner) transport(profile string) (http.RoundTripper, error) {
	if profile != "" && profile != "standard" {
		return r.browserTransport(profile)
	}
	return &http.Transport{
		DialContext: r.dial, DisableKeepAlives: true, ForceAttemptHTTP2: true,
		TLSClientConfig:    &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: r.Roots},
		DisableCompression: true, MaxResponseHeaderBytes: 256 << 10, TLSHandshakeTimeout: 12 * time.Second,
	}, nil
}

func redirects(follow bool) func(*http.Request, []*http.Request) error {
	return func(next *http.Request, via []*http.Request) error {
		if !follow {
			return http.ErrUseLastResponse
		}
		original := via[0].URL
		if len(via) > 5 || next.URL.User != nil || !strings.EqualFold(next.URL.Scheme, original.Scheme) || !strings.EqualFold(next.URL.Host, original.Host) {
			return errRedirect
		}
		return nil
	}
}

// Never return url.Error.Error(): it includes the request URL and query.
func networkError(err error) error {
	for _, e := range []error{context.Canceled, context.DeadlineExceeded, errNetwork, errRedirect, errProtocol} {
		if errors.Is(err, e) {
			return e
		}
	}
	var unknown x509.UnknownAuthorityError
	var wrongName x509.HostnameError
	var invalid x509.CertificateInvalidError
	var dns *net.DNSError
	var timeout net.Error
	var u *url.Error
	switch {
	case errors.As(err, &unknown), errors.As(err, &wrongName), errors.As(err, &invalid):
		return errors.New("TLS 证书验证失败，请检查域名、有效期及信任链")
	case errors.As(err, &dns):
		return errors.New("DNS 解析失败")
	case errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("网络连接超时")
	case errors.As(err, &u):
		return fmt.Errorf("%s 请求失败，请检查目标、网络及 TLS 设置", u.Op)
	}
	return errors.New("网络请求失败")
}

// CheckHost can reject a literal address without resolving any domain.
// The dialer always applies the full policy again at connection time.
func CheckHost(raw string, private bool) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("无法识别目标地址")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !private && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return errNetwork
	}
	if ip, e := netip.ParseAddr(host); e == nil && !permitted(ip, private) {
		return errNetwork
	}
	return nil
}
