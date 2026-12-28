package run

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"autotask/internal/plan"
)

var (
	errProxy     = errors.New("代理连接或隧道失败，请检查协议、端口和 CONNECT 权限。未回退直连")
	errProxyAuth = errors.New("代理不接受当前认证，请检查代理密钥与认证方式")
	errDoH       = errors.New("DoH 查询、证书或响应无效。未回退系统 DNS")
	errResolve   = errors.New("目标域名没有符合条件的 DNS 记录")
)

type lookupCache struct {
	ctx    context.Context
	mu     sync.Mutex
	values map[string]lookupValue
}
type lookupValue struct {
	ips   []netip.Addr
	until time.Time
}

func CheckNetwork(n plan.Network, caps plan.Capabilities) error {
	if err := n.Validate(false); err != nil {
		return err
	}
	if p := n.Proxy; p.Mode == "custom" {
		if err := CheckHost(p.URL, caps.Private); err != nil {
			u, _ := url.Parse(p.URL)
			ip, _ := netip.ParseAddr(u.Hostname())
			if !caps.LocalProxy || !(ip.IsLoopback() || strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "localhost")) {
				return errors.New("请在「实例设置」开启本机代理。私网代理需开启私网访问，特殊地址不可用")
			}
		}
		if p.Bootstrap != "" {
			ip, _ := netip.ParseAddr(p.Bootstrap)
			if !permitted(ip, caps.Private) && !(caps.LocalProxy && ip.IsLoopback()) {
				return errNetwork
			}
		}
	}
	if d := n.DNS; d.Mode == "doh" {
		if err := CheckHost(d.URL, caps.Private); err != nil {
			return err
		}
		if d.Bootstrap != "" {
			ip, _ := netip.ParseAddr(d.Bootstrap)
			if !permitted(ip, caps.Private) {
				return errNetwork
			}
		}
	}
	return nil
}

func (r *Runner) prepareRoute(ctx context.Context) error {
	if err := CheckNetwork(r.route, r.Capabilities()); err != nil {
		return err
	}
	p := r.route.Proxy
	if p.Mode == "custom" && p.SecretRef != "" && p.Credential == "" {
		return errProxyAuth
	}
	r.resolver = &lookupCache{ctx: ctx, values: map[string]lookupValue{}}
	return nil
}

// Validate the complete answer set, not just the first IP that connects.
// Only the expressly configured proxy is eligible for the loopback exception.
func (r Runner) checked(ips []netip.Addr, proxy bool) ([]netip.Addr, error) {
	if len(ips) == 0 {
		return nil, errResolve
	}
	if len(ips) > 128 {
		return nil, errNetwork
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		loopbackProxy := proxy && ip.Zone() == "" && ip.IsLoopback()
		if !permitted(ip, r.AllowPrivate) && !(r.AllowLocalProxy && loopbackProxy) {
			return nil, errNetwork
		}
		if (ip.IsLoopback() || ip.IsPrivate()) && r.AuthorizeLocal != nil && !r.AuthorizeLocal(loopbackProxy) {
			return nil, errNetwork
		}
	}
	return ips, nil
}

func (r Runner) resolve(ctx context.Context, host, bootstrap string, infra, proxy bool) ([]netip.Addr, error) {
	if bootstrap != "" {
		host = bootstrap
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		return r.checked([]netip.Addr{ip}, proxy)
	}
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == "" || strings.ContainsAny(name, "[]:%") {
		return nil, errResolve
	}
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		if !r.AllowPrivate && !(proxy && r.AllowLocalProxy && name == "localhost") {
			return nil, errNetwork
		}
		return r.checked([]netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, proxy)
	}
	if !infra && r.route.DNS.Mode == "doh" {
		if r.resolver == nil {
			return nil, errDoH
		}
		cache := r.resolver
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if v, ok := cache.values[name]; ok && time.Now().Before(v.until) {
			// A valid DNS answer can outlive its caller's local access grant.
			return r.checked(v.ips, false)
		}
		ips, ttl, e := r.doh(ctx, name)
		if e != nil {
			return nil, e
		}
		ips, e = r.checked(ips, false)
		if e == nil && ttl > 0 && len(cache.values) < 16 {
			cache.values[name] = lookupValue{ips, time.Now().Add(min(ttl, 30*time.Second))}
		}
		return ips, e
	}
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil {
		return nil, e
	}
	// A configured loopback address (literal or bootstrap IP) is explicit.
	// Resolving an unrelated proxy hostname must not acquire that permission.
	return r.checked(ips, false)
}

func dialIPs(ctx context.Context, network string, ips []netip.Addr, port string) (net.Conn, error) {
	var err error = errResolve
	d := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var c net.Conn
		c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
	}
	return nil, err
}

func (r Runner) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return nil, errNetwork
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	// The standard HTTP transport may detach a dial context from its request.
	// Stop outstanding proxies and lookups when the whole attempt ends.
	if r.resolver != nil {
		stop := context.AfterFunc(r.resolver.ctx, cancel)
		defer stop()
	}
	ips, e := r.resolve(ctx, host, "", false, false)
	if e != nil {
		return nil, e
	}
	return r.connect(ctx, network, ips, port)
}

func (r Runner) connect(ctx context.Context, network string, ips []netip.Addr, port string) (net.Conn, error) {
	if r.route.Proxy.Mode != "custom" {
		return dialIPs(ctx, network, ips, port)
	}
	var err error = errProxy
	for _, ip := range ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var c net.Conn
		c, err = r.tunnel(ctx, ip.Unmap(), port)
		if err == nil {
			return c, nil
		}
		if errors.Is(err, errProxyAuth) || errors.Is(err, errNetwork) {
			break
		}
	}
	return nil, err
}
