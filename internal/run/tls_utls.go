//go:build utls

package run

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	tls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"
)

const HasUTLS = true

type browserRT struct {
	runner Runner
	hello  tls.ClientHelloID
}

func (r Runner) browserTransport(profile string) (http.RoundTripper, error) {
	id, ok := map[string]tls.ClientHelloID{"chrome": tls.HelloChrome_Auto, "firefox": tls.HelloFirefox_Auto, "safari": tls.HelloSafari_Auto}[profile]
	if !ok {
		return nil, errors.New("未知的 TLS 配置")
	}
	return browserRT{runner: r, hello: id}, nil
}

// One request per connection. Dispatch the negotiated ALPN explicitly;
// net/http does not inspect the TLS state of third-party connection types.
func (tr browserRT) RoundTrip(req *http.Request) (*http.Response, error) {
	handedOff := false
	defer func() {
		if !handedOff && req.Body != nil {
			req.Body.Close()
		}
	}()
	if req.URL.Scheme != "https" {
		return nil, errProtocol
	}
	host, port := req.URL.Hostname(), req.URL.Port()
	if port == "" {
		port = "443"
	}
	raw, err := tr.runner.dial(req.Context(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{ServerName: host, RootCAs: tr.runner.Roots, MinVersion: tls.VersionTLS12}
	if cert := tr.runner.certificate; cert != nil {
		cfg.Certificates = []tls.Certificate{{Certificate: cert.Certificate, PrivateKey: cert.PrivateKey, Leaf: cert.Leaf}}
	}
	conn := tls.UClient(raw, cfg, tr.hello)
	ctx, cancel := context.WithTimeout(req.Context(), 12*time.Second)
	defer cancel()
	if err = conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	state := conn.ConnectionState()
	if state.Version < tls.VersionTLS12 || len(state.VerifiedChains) == 0 {
		raw.Close()
		return nil, errProtocol
	}
	var resp *http.Response
	switch state.NegotiatedProtocol {
	case "h2":
		h2 := &http2.Transport{DisableCompression: true, MaxHeaderListSize: 256 << 10}
		cc, e := h2.NewClientConn(conn)
		if e != nil {
			raw.Close()
			return nil, e
		}
		handedOff = true
		resp, err = cc.RoundTrip(req)
	case "", "http/1.1":
		var once sync.Once
		h1 := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 256 << 10,
			DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
				var c net.Conn
				once.Do(func() { c = conn })
				if c == nil {
					return nil, errProtocol
				}
				return c, nil
			},
		}
		handedOff = true
		resp, err = h1.RoundTrip(req)
	default:
		err = errProtocol
	}
	if err != nil {
		raw.Close()
		return nil, err
	}
	resp.Body = &connectionBody{ReadCloser: resp.Body, raw: raw}
	return resp, nil
}

type connectionBody struct {
	io.ReadCloser
	raw net.Conn
}

func (b *connectionBody) Close() error {
	defer b.raw.Close()
	return b.ReadCloser.Close()
}
