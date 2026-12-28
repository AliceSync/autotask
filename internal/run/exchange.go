package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

var errExchange = errors.New("令牌响应无效，请检查授权方式、JSON 字段和服务端返回格式")

// One exchange per attempt. Only a caller-selected token is consumed.
// Neither raw replies nor refreshed credentials go into state or logs.
func exchange(parent context.Context, tr http.RoundTripper, b plan.Auth) (string, error) {
	if tr == nil {
		return "", errExchange
	}
	ctx, stop := context.WithTimeout(parent, 20*time.Second)
	defer stop()
	x := b.Exchange
	mime, body := x.ContentType, x.Body
	if b.Type == "oauth2" {
		mime = "application/x-www-form-urlencoded"
		form := url.Values{"grant_type": {x.Grant}}
		if x.Scope != "" {
			form.Set("scope", x.Scope)
		}
		if x.Audience != "" {
			form.Set("audience", x.Audience)
		}
		if x.Grant == "refresh_token" {
			refresh := x.Refresh
			if x.ClientAuth == "none" {
				refresh = b.Value
			}
			if refresh == "" {
				return "", errAuthInput
			}
			form.Set("refresh_token", refresh)
		}
		if x.ClientAuth == "body" || x.ClientAuth == "none" {
			form.Set("client_id", x.ClientID)
		}
		if x.ClientAuth == "body" {
			form.Set("client_secret", b.Value)
		}
		body = form.Encode()
	} else {
		switch {
		case body == "{{secret}}":
			body = b.Value
		case mime == "application/json":
			encoded, _ := json.Marshal(b.Value)
			body = strings.Replace(body, "{{json:secret}}", string(encoded), 1)
		default:
			body = strings.Replace(body, "{{url:secret}}", url.QueryEscape(b.Value), 1)
		}
		if mime == "application/json" {
			if _, err := jsondata.Decode([]byte(body)); err != nil {
				return "", errAuthInput
			}
		} else if _, err := url.ParseQuery(body); err != nil {
			return "", errAuthInput
		}
	}
	req, e := http.NewRequestWithContext(ctx, "POST", x.URL, strings.NewReader(body))
	if e != nil {
		return "", errExchange
	}
	if b.Type == "oauth2" && (x.ClientAuth == "" || x.ClientAuth == "basic") {
		req.SetBasicAuth(url.QueryEscape(x.ClientID), url.QueryEscape(b.Value))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", mime)
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("User-Agent", userAgent)
	client := http.Client{Transport: tr, CheckRedirect: redirects(false)}
	resp, e := client.Do(req)
	if e != nil {
		return "", fmt.Errorf("令牌交换失败，%w", networkError(e))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("令牌端点返回 HTTP %d，未发送业务请求", resp.StatusCode)
	}
	const maxTokenBody = 256 << 10
	if !identityResponse(resp) || resp.ContentLength > maxTokenBody {
		return "", errExchange
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, maxTokenBody+1))
	if e != nil || len(raw) > maxTokenBody {
		return "", errExchange
	}
	doc, e := jsondata.Decode(raw)
	if e != nil {
		return "", errExchange
	}
	ptr := x.Pointer
	if ptr == "" {
		ptr = "/access_token"
	}
	val, exists := jsondata.Lookup(doc, ptr)
	token, ok := val.(string)
	if !ok || !exists || !tokenValue(token) {
		return "", errExchange
	}
	if b.Type == "oauth2" {
		if wrong, found := jsondata.Lookup(doc, "/error"); found && wrong != nil {
			return "", errExchange
		}
		if kind, present := jsondata.Lookup(doc, "/token_type"); present {
			if text, ok := kind.(string); !ok || !strings.EqualFold(text, "Bearer") {
				return "", errExchange
			}
		}
	}
	return token, nil
}
