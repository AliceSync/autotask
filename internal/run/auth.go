package run

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"autotask/internal/plan"
)

var (
	errAuthInput = errors.New("认证数据与配置不符，请检查所选密钥和参数")
	errChallenge = errors.New("Digest 质询无效或算法、qop 与配置不匹配")
	errSigning   = errors.New("动态签名失败，请检查算法、请求格式与密钥")
)

type prepareCredential func(*http.Request) error
type credentialTransport struct {
	host   string
	base   http.RoundTripper
	put    prepareCredential
	digest *plan.Auth
}

func (tr credentialTransport) CloseIdleConnections() {
	if c, ok := tr.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
func (tr credentialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	closeInput := func() {
		if req.Body != nil {
			req.Body.Close()
		}
	}
	if req.URL.Scheme != "https" || req.URL.Host != tr.host || req.URL.User != nil || req.Host != "" && req.Host != tr.host {
		closeInput()
		return nil, errRedirect
	}
	wire := req.Clone(req.Context())
	if tr.put != nil {
		if err := tr.put(wire); err != nil {
			closeInput()
			return nil, err
		}
	}
	resp, err := tr.base.RoundTrip(wire)
	if err == nil && resp != nil && tr.digest != nil && resp.StatusCode == 401 {
		resp, err = digestRetry(tr.base, req, resp, *tr.digest)
	}
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

func account(b plan.Auth) (string, string, error) {
	user, pw := b.Username, b.Value
	if user == "" {
		user, pw, _ = strings.Cut(b.Value, ":")
	}
	if user == "" || pw == "" || len(user) > 512 || !plan.ValidHeaderValue(user) || !plan.ValidHeaderValue(pw) {
		return "", "", errAuthInput
	}
	return user, pw, nil
}
func tokenValue(value string) bool {
	return value != "" && len(value) <= 16384 && plan.ValidHeaderValue(value) && strings.TrimSpace(value) == value
}

// Apply to the private wire clone so query credentials cannot enter the
// reusable Range request, subscription base URL, redirects or history.
func placeToken(req *http.Request, b plan.Auth, value string) error {
	if !tokenValue(value) {
		return errAuthInput
	}
	switch b.Target() {
	case "cookie":
		c := &http.Cookie{Name: b.Parameter, Value: value}
		if c.Valid() != nil || strings.ContainsAny(value, " ,") {
			return errAuthInput
		}
		req.Header.Set("Cookie", c.String())
	case "query":
		fields, e := url.ParseQuery(req.URL.RawQuery)
		if e != nil || fields.Has(b.Parameter) {
			return errAuthInput
		}
		if req.URL.RawQuery != "" {
			req.URL.RawQuery += "&"
		}
		req.URL.RawQuery += url.QueryEscape(b.Parameter) + "=" + url.QueryEscape(value)
	case "header":
		header, prefix := b.TokenHeader()
		req.Header.Set(header, prefix+value)
	default:
		return errAuthInput
	}
	return nil
}

func authorize(ctx context.Context, b plan.Auth, msg *http.Request, body string, base, aux http.RoundTripper) (http.RoundTripper, error) {
	if b.Value == "" || len(b.Value) > 16384 {
		return nil, errAuthInput
	}
	tr := credentialTransport{base: base, host: msg.URL.Host}
	set := func(name, value string) prepareCredential {
		return func(req *http.Request) error { req.Header.Set(name, value); return nil }
	}
	switch b.Type {
	case "header", "bearer":
		if !tokenValue(b.Value) {
			return nil, errAuthInput
		}
		if b.Type == "bearer" {
			tr.put = set("Authorization", "Bearer "+b.Value)
		} else {
			tr.put = set(b.Header, b.Value)
		}
	case "basic", "digest":
		user, pw, err := account(b)
		if err != nil {
			return nil, err
		}
		if b.Type == "digest" {
			tr.digest = &b
		} else {
			tr.put = func(req *http.Request) error { req.SetBasicAuth(user, pw); return nil }
		}
	case "cookie", "query":
		tr.put = func(req *http.Request) error { return placeToken(req, b, b.Value) }
	case "oauth2", "exchange":
		v, e := exchange(ctx, aux, b)
		if e != nil {
			return nil, e
		}
		tr.put = func(req *http.Request) error { return placeToken(req, b, v) }
	case "jwt":
		signer, e := newJWT(*b.JWT, b.Value)
		if e != nil {
			return nil, e
		}
		tr.put = func(req *http.Request) error {
			token, err := signer(time.Now())
			if err != nil {
				return errSigning
			}
			return placeToken(req, b, token)
		}
	case "aws4":
		if !tokenValue(b.AWS.Access) || b.AWS.SessionRef != "" && !tokenValue(b.AWS.Session) {
			return nil, errAuthInput
		}
		tr.put = func(req *http.Request) error { return signAWS(req, body, b, time.Now().UTC()) }
	case "hmac":
		s, e := newSigner(*b.Signing, b.Value, body)
		if e != nil {
			return nil, e
		}
		clock, e := synchronize(ctx, aux, msg, s.rule)
		if e != nil {
			return nil, e
		}
		return signingTransport{base: base, signer: s, clock: clock, host: msg.URL.Host}, nil
	default:
		return nil, errAuthInput
	}
	return tr, nil
}
