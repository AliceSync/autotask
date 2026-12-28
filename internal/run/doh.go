package run

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// DoH uses a separate standard TLS client with the same proxy. No origin
// credentials, certificate, cookies or headers are forwarded to the resolver.
// Bootstrap the resolver itself without ever recursing into this dialer.
func (r Runner) doh(parent context.Context, name string) ([]netip.Addr, time.Duration, error) {
	cfg := r.route.DNS
	u, e := url.Parse(cfg.URL)
	if e != nil {
		return nil, 0, errDoH
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: r.Roots},
		ForceAttemptHTTP2: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10,
		DialContext: func(cx context.Context, netw, address string) (net.Conn, error) {
			cx, done := context.WithTimeout(cx, 10*time.Second)
			defer done()
			stop := context.AfterFunc(ctx, done)
			defer stop()
			_, port, e := net.SplitHostPort(address)
			if e != nil {
				return nil, errDoH
			}
			ips, e := r.resolve(cx, u.Hostname(), cfg.Bootstrap, true, false)
			if e != nil {
				return nil, e
			}
			return r.connect(cx, netw, ips, port)
		},
	}
	client := &http.Client{Transport: tr, CheckRedirect: redirects(false)}
	defer client.CloseIdleConnections()
	f := func(typ uint16) (answer, error) {
		host := name
		ttl := 30 * time.Second
		seen := map[string]bool{}
		for range 6 {
			if seen[host] {
				return answer{}, errDoH
			}
			seen[host] = true
			value, err := queryDNS(ctx, client, cfg.URL, host, typ)
			if err != nil {
				return answer{}, err
			}
			ttl = min(ttl, value.ttl)
			if value.alias == "" {
				value.ttl = ttl
				return value, nil
			}
			host = value.alias
		}
		return answer{}, errDoH
	}
	var a, aaaa answer
	var err4, err6 error
	switch cfg.Family {
	case "ipv4":
		a, err4 = f(dnsA)
	case "ipv6":
		aaaa, err6 = f(dnsAAAA)
	default:
		finished := make(chan struct{})
		go func() { defer close(finished); aaaa, err6 = f(dnsAAAA) }()
		a, err4 = f(dnsA)
		<-finished
	}
	if err4 != nil {
		return nil, 0, err4
	}
	if err6 != nil {
		return nil, 0, err6
	}
	if len(a.ips) == 0 {
		return aaaa.ips, aaaa.ttl, nil
	}
	if len(aaaa.ips) == 0 {
		return a.ips, a.ttl, nil
	}
	return append(a.ips, aaaa.ips...), min(a.ttl, aaaa.ttl), nil
}
func queryDNS(ctx context.Context, client *http.Client, endpoint, host string, typ uint16) (answer, error) {
	data, e := dnsQuestion(host, typ)
	if e != nil {
		return answer{}, errDoH
	}
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(data))
	if e != nil {
		return answer{}, errDoH
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", userAgent)
	resp, e := client.Do(req)
	if e != nil {
		for _, kind := range []error{errProxy, errProxyAuth, errNetwork, context.Canceled} {
			if errors.Is(e, kind) {
				return answer{}, kind
			}
		}
		return answer{}, errDoH
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !matchesMedia(resp.Header, "application/dns-message") || !identityResponse(resp) || resp.ContentLength > 65535 {
		return answer{}, errDoH
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if e != nil {
		return answer{}, errDoH
	}
	return parseDNS(raw, host, typ)
}
