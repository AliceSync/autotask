package run

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// All proxies receive a numeric destination. The actual Host header,
// origin TLS certificate and SNI still belong to the requested hostname.
func (r Runner) tunnel(ctx context.Context, ip netip.Addr, port string) (net.Conn, error) {
	p := r.route.Proxy
	u, e := url.Parse(p.URL)
	if e != nil {
		return nil, errProxy
	}
	proxyPort := u.Port()
	if proxyPort == "" {
		proxyPort = map[string]string{"http": "80", "https": "443", "socks5": "1080"}[u.Scheme]
	}
	targets, e := r.resolve(ctx, u.Hostname(), p.Bootstrap, true, true)
	if e != nil {
		if e == errNetwork {
			return nil, e
		}
		return nil, errProxy
	}
	raw, e := dialIPs(ctx, "tcp", targets, proxyPort)
	if e != nil {
		return nil, errProxy
	}
	success := false
	defer func() {
		if !success {
			raw.Close()
		}
	}()
	// A cancelled negotiation must not leave a blocked reader. Disarm the
	// callback before returning the live connection to an origin transport.
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	limit := time.Now().Add(8 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(limit) {
		limit = d
	}
	if raw.SetDeadline(limit) != nil {
		return nil, errProxy
	}
	c := raw
	if u.Scheme == "https" {
		tc := tls.Client(raw, &tls.Config{RootCAs: r.Roots, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, errProxy
		}
		c = tc
	}
	switch u.Scheme {
	case "socks5":
		e = socksTunnel(c, ip, port, p.Credential)
	case "http", "https":
		e = httpTunnel(c, ip, port, p.Credential)
	default:
		e = errProxy
	}
	if e != nil {
		return nil, e
	}
	if !stop() || ctx.Err() != nil || raw.SetDeadline(time.Time{}) != nil {
		return nil, errProxy
	}
	success = true
	return c, nil
}
func httpTunnel(c net.Conn, ip netip.Addr, port, credential string) error {
	n, e := strconv.Atoi(port)
	if e != nil || n <= 0 || n > 65535 {
		return errProxy
	}
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(n))
	headers := "CONNECT " + addr + " HTTP/1.1\r\nHost: " + addr + "\r\n"
	if credential != "" {
		headers += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(credential)) + "\r\n"
	}
	if _, e = io.WriteString(c, headers+"\r\n"); e != nil {
		return errProxy
	}
	reader := bufio.NewReader(io.LimitReader(c, 16<<10))
	resp, e := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if e != nil {
		return errProxy
	}
	if resp.StatusCode == 407 {
		return errProxyAuth
	}
	if resp.StatusCode != 200 || reader.Buffered() != 0 || len(resp.TransferEncoding) != 0 || resp.ContentLength > 0 {
		return errProxy
	}
	return nil
}
func socksTunnel(c net.Conn, ip netip.Addr, port, credential string) error {
	method := byte(0)
	if credential != "" {
		method = 2
	}
	if _, err := c.Write([]byte{5, 1, method}); err != nil {
		return errProxy
	}
	var result [4]byte
	if _, err := io.ReadFull(c, result[:2]); err != nil || result[0] != 5 {
		return errProxy
	}
	if result[1] != method {
		return errProxyAuth
	}
	if method == 2 {
		user, pass, ok := strings.Cut(credential, ":")
		if !ok || len(user) < 1 || len(user) > 255 || len(pass) < 1 || len(pass) > 255 {
			return errProxyAuth
		}
		data := append([]byte{1, byte(len(user))}, user...)
		data = append(data, byte(len(pass)))
		data = append(data, pass...)
		if _, err := c.Write(data); err != nil {
			return errProxy
		}
		if _, err := io.ReadFull(c, result[:2]); err != nil || result[0] != 1 || result[1] != 0 {
			return errProxyAuth
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return errProxy
	}
	atyp := byte(1)
	if ip.Is6() {
		atyp = 4
	}
	req := append([]byte{5, 1, 0, atyp}, ip.AsSlice()...)
	req = binary.BigEndian.AppendUint16(req, uint16(n))
	if _, err = c.Write(req); err != nil {
		return errProxy
	}
	if _, err = io.ReadFull(c, result[:]); err != nil || result[0] != 5 || result[1] != 0 || result[2] != 0 {
		return errProxy
	}
	size := 0
	switch result[3] {
	case 1:
		size = 4
	case 4:
		size = 16
	case 3:
		if _, err = io.ReadFull(c, result[:1]); err != nil || result[0] == 0 {
			return errProxy
		}
		size = int(result[0])
	default:
		return errProxy
	}
	if _, err := io.CopyN(io.Discard, c, int64(size+2)); err != nil {
		return errProxy
	}
	return nil
}
