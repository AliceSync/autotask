package run

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"autotask/internal/buildinfo"
	"autotask/internal/plan"
)

var userAgent = buildinfo.UserAgent

func (r Runner) request(ctx context.Context, a plan.Action) (Result, error) {
	var out Result
	req := *a.Request
	if err := a.CheckAuth(); err != nil {
		return out, err
	}
	if _, err := plan.CheckURL(req.URL); err != nil {
		return out, err
	}
	msg, err := http.NewRequestWithContext(ctx, req.Method, req.URL, strings.NewReader(req.Body))
	if err != nil {
		return out, errors.New("创建 HTTP 请求失败")
	}
	for _, h := range req.Headers {
		if plan.ForbiddenHeader(h.Name) || !plan.ValidHeaderValue(h.Value) {
			return out, errors.New("请求头无效")
		}
		msg.Header.Add(h.Name, h.Value)
	}
	if msg.Header.Get("User-Agent") == "" {
		msg.Header.Set("User-Agent", userAgent)
	}
	if msg.Header.Get("Accept-Encoding") == "" {
		msg.Header.Set("Accept-Encoding", "identity")
	}
	if a.Network != nil {
		if err := a.Network.Validate(false); err != nil {
			return out, err
		}
		r.route = *a.Network
	}
	if err := r.prepareRoute(ctx); err != nil {
		return out, err
	}
	aux := r
	if id := a.Identity; id != nil {
		pair, e := tls.X509KeyPair([]byte(id.Cert), []byte(id.Key))
		if e != nil {
			return out, errors.New("无法载入客户端证书与私钥，请检查 PEM 格式及配对关系")
		}
		r.certificate = &pair
		req.Preview = false
	}
	tr, err := r.transport(req.TLS)
	if err != nil {
		return out, err
	}
	limit := func(base http.RoundTripper) http.RoundTripper {
		if a.IsFile() {
			return downloadTransport{base: base, pool: r.Pool}
		}
		return base
	}
	if b := a.Auth; b != nil {
		req.Preview = false
		var helper http.RoundTripper
		if b.Exchange != nil || b.Signing != nil && b.Signing.ClockPath != "" {
			base, e := aux.transport(req.TLS)
			if e != nil {
				return out, e
			}
			if c, ok := base.(interface{ CloseIdleConnections() }); ok {
				defer c.CloseIdleConnections()
			}
			helper = limit(base)
		}
		tr, err = authorize(ctx, *b, msg, req.Body, tr, helper)
		if err != nil {
			return out, err
		}
	}
	// Wait for a connection before generating the timestamp and nonce.
	client := &http.Client{Transport: limit(tr), CheckRedirect: redirects(req.Follow)}
	defer client.CloseIdleConnections()
	switch a.Destination() {
	case "file", "archive":
		req.CredentialRef = ""
		if a.Auth != nil {
			req.CredentialRef = a.Auth.SecretRef
		}
		return r.fetchFile(ctx, client, msg, plan.Transfer{Request: req, Output: *a.Output})
	case "inbox":
		return collect(client, msg, a)
	case "response":
		return readResponse(client, msg, req)
	default:
		return out, errors.New("未知响应处理方式")
	}
}

func readResponse(client *http.Client, msg *http.Request, req plan.Request) (Result, error) {
	var out Result
	resp, err := client.Do(msg)
	if err != nil {
		return out, networkError(err)
	}
	defer resp.Body.Close()
	out.HTTPStatus = resp.StatusCode
	out.Protocol = resp.Proto
	out.Summary = fmt.Sprintf("%s · %d", resp.Proto, resp.StatusCode)
	matches, err := plan.MatchStatus(req.Expect, resp.StatusCode)
	if err != nil {
		return out, err
	}
	if req.Preview || req.Contains != "" || req.Extract != "" {
		limit := int64(8193)
		if req.Extract != "" {
			limit = (2 << 20) + 1
		} else if req.Contains != "" {
			limit = 2 << 20
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
		if err != nil {
			return out, errors.New("读取响应失败")
		}
		if req.Preview {
			out.Output = Clip(string(b), 8192)
		}
		if matches && req.Extract != "" {
			out.Payload, err = extractJSON(b, req.Extract)
			if err != nil {
				return out, err
			}
		}
		if matches && req.Contains != "" && !bytes.Contains(b, []byte(req.Contains)) {
			return out, errors.New("响应前 2 MiB 未包含指定内容")
		}
	}
	if !matches {
		return out, fmt.Errorf("状态码 %d 不符合预期", resp.StatusCode)
	}
	return out, nil
}
