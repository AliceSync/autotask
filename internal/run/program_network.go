package run

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"autotask/internal/plan"
)

// A child can choose to honor HTTP proxy variables. Give it a short-lived
// loopback endpoint, never the user's upstream proxy URL or password. This
// controls cooperating clients only. Running a program does not sandbox it.
type programProxy struct {
	runner              Runner
	server              *http.Server
	forward             *httputil.ReverseProxy
	address, key, basic string
	cancel              context.CancelFunc
	stopped             chan struct{}
	mu                  sync.Mutex
	closing             bool
	active              sync.WaitGroup
	slots               chan struct{}
}

func (r Runner) programRoute(parent context.Context, n plan.Network) (*programProxy, error) {
	if err := n.Validate(false); err != nil {
		return nil, err
	}
	if n.Proxy.Mode != "custom" && n.DNS.Mode != "doh" {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	r.route = n
	if err := r.prepareRoute(ctx); err != nil {
		cancel()
		return nil, err
	}
	upstream, err := r.transport("standard")
	if err != nil {
		cancel()
		return nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		return nil, errors.New("无法为当前程序创建临时回环代理")
	}
	quiet := log.New(io.Discard, "", 0)
	p := &programProxy{
		runner: r, address: ln.Addr().String(), key: rand.Text(), cancel: cancel,
		stopped: make(chan struct{}), slots: make(chan struct{}, 32),
	}
	p.basic = base64.StdEncoding.EncodeToString([]byte("task:" + p.key))
	p.forward = &httputil.ReverseProxy{
		Transport: upstream, ErrorLog: quiet, FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			// Rewrite runs after hop-by-hop headers have been removed.
			r.Out.Header.Del("Proxy-Authorization")
			r.Out.Host = r.Out.URL.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "Task network unavailable", http.StatusBadGateway)
		},
	}
	p.server = &http.Server{
		Handler: p, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second,
		MaxHeaderBytes: 32 << 10, ErrorLog: quiet, BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() { defer close(p.stopped); _ = p.server.Serve(ln) }()
	context.AfterFunc(ctx, func() { _ = p.server.Close() })
	return p, nil
}

func (p *programProxy) env() []string {
	if p == nil {
		return []string{"NO_PROXY=*", "no_proxy=*"}
	}
	endpoint := "http://task:" + p.key + "@" + p.address
	var vars []string
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		vars = append(vars, name+"="+endpoint, strings.ToLower(name)+"="+endpoint)
	}
	return vars
}

func (p *programProxy) mask(text string) string {
	if p == nil {
		return text
	}
	return strings.NewReplacer(p.basic, "[masked]", p.key, "[masked]").Replace(text)
}

func (p *programProxy) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	p.cancel()
	<-p.stopped
	p.active.Wait()
}

// Serialize handler registration with close, including hijacked connections
// which http.Server.Close cannot track by itself.
func (p *programProxy) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	p.mu.Lock()
	if p.closing || req.Context().Err() != nil {
		p.mu.Unlock()
		http.Error(w, "Task stopped", http.StatusServiceUnavailable)
		return
	}
	p.active.Add(1)
	p.mu.Unlock()
	defer p.active.Done()
	auth := req.Header.Values("Proxy-Authorization")
	if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Basic "+p.basic)) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="task"`)
		w.Header().Set("Connection", "close")
		http.Error(w, "Proxy authorization required", http.StatusProxyAuthRequired)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		http.Error(w, "Task connection limit", http.StatusServiceUnavailable)
		return
	}
	if req.Method == http.MethodConnect {
		p.connect(w, req)
		return
	}
	if req.URL.Scheme != "http" || req.URL.Host == "" || req.URL.User != nil || req.Header.Get("Upgrade") != "" {
		http.Error(w, "Expected absolute HTTP URL", http.StatusBadRequest)
		return
	}
	if _, err := plan.CheckURL(req.URL.String()); err != nil {
		http.Error(w, "Invalid HTTP destination", http.StatusBadRequest)
		return
	}
	p.forward.ServeHTTP(w, req)
}

// CONNECT is opaque. The child performs its own TLS handshake and verifies
// the target certificate. The routing layer resolves and checks the address.
func (p *programProxy) connect(w http.ResponseWriter, req *http.Request) {
	host, port, err := net.SplitHostPort(req.Host)
	num, e := strconv.Atoi(port)
	if err != nil || e != nil || num <= 0 || num > 65535 || host == "" || req.Host != req.URL.Host ||
		req.URL.User != nil || req.URL.Path != "" || req.URL.RawQuery != "" || req.ContentLength != 0 || len(req.TransferEncoding) != 0 {
		http.Error(w, "Invalid CONNECT destination", http.StatusBadRequest)
		return
	}
	remote, err := p.runner.dial(req.Context(), "tcp", net.JoinHostPort(host, strconv.Itoa(num)))
	if err != nil {
		http.Error(w, "Task network unavailable", http.StatusBadGateway)
		return
	}
	defer remote.Close()
	client, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	stop := context.AfterFunc(req.Context(), func() { client.Close(); remote.Close() })
	defer stop()
	if _, err := buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buf.Flush() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(remote, buf.Reader)
		if c, ok := remote.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
		} else {
			_ = remote.Close()
		}
	}()
	_, _ = io.Copy(client, remote)
	client.Close()
	remote.Close()
	<-done
}
