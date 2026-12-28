package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

type Notification struct {
	Title   string `json:"title"`
	Message string `json:"message"`
	TaskID  string `json:"task_id,omitempty"`
	RunID   string `json:"run_id,omitempty"`
	Status  string `json:"status"`
}

// Push never inherits an origin's cookies, identity, custom headers or
// client certificate. The already resolved network is the only shared input.
func (r Runner) Push(ctx context.Context, ch plan.Channel, n Notification) (int, error) {
	if err := ch.Validate(); err != nil {
		return 0, err
	}
	endpoint, e := plan.CheckURL(ch.Endpoint)
	if e != nil || endpoint.Scheme != "https" || ch.SecretRef != "" && !tokenValue(ch.Credential) {
		return 0, errAuthInput
	}
	if err := CheckHost(ch.Endpoint, r.AllowPrivate); err != nil {
		return 0, err
	}
	r.route = ch.Network
	r.certificate = nil
	if err := r.prepareRoute(ctx); err != nil {
		return 0, err
	}
	n.Title, n.Message = Clip(n.Title, 256), Clip(n.Message, 3000)
	values := map[string]any{"title": n.Title}
	headers := http.Header{}
	var payload any = values
	switch ch.Type {
	case "ntfy":
		if ch.TopicValue == "" {
			return 0, errAuthInput
		}
		values["message"], values["topic"] = n.Message, ch.TopicValue
		if ch.Priority > 0 {
			values["priority"] = ch.Priority
		}
		if ch.Credential != "" {
			headers.Set("Authorization", "Bearer "+ch.Credential)
		}
	case "bark":
		values["device_key"], values["body"] = ch.Credential, n.Message
		if ch.Group != "" {
			values["group"] = ch.Group
		}
	case "gotify":
		values["message"], values["priority"] = n.Message, ch.Priority
		headers.Set("X-Gotify-Key", ch.Credential)
	case "webhook":
		payload = n
		if ch.Payload != "" {
			raw, err := ch.WebhookPayload(map[string]string{
				"title": n.Title, "message": n.Message, "status": n.Status,
				"content": n.Title + "\n" + n.Message, "task_id": n.TaskID, "run_id": n.RunID,
			})
			if err != nil {
				return 0, err
			}
			payload = raw
		}
		if ch.Credential != "" {
			if ch.Header == "" {
				headers.Set("Authorization", "Bearer "+ch.Credential)
			} else {
				headers.Set(ch.Header, ch.Credential)
			}
		}
	}
	raw, e := json.Marshal(payload)
	if e != nil {
		return 0, errors.New("通知正文编码失败")
	}
	req, e := http.NewRequestWithContext(ctx, "POST", ch.Endpoint, bytes.NewReader(raw))
	if e != nil {
		return 0, errors.New("推送地址无效")
	}
	req.Header = headers
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-store")
	tr, e := r.transport("standard")
	if e != nil {
		return 0, e
	}
	client := http.Client{Transport: tr, CheckRedirect: redirects(false)}
	defer client.CloseIdleConnections()
	resp, e := client.Do(req)
	if e != nil {
		return 0, networkError(e)
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if code < 200 || code >= 300 {
		return code, fmt.Errorf("推送端点返回 HTTP %d", code)
	}
	if ch.Type == "bark" {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		doc, parseErr := jsondata.Decode(b)
		result, _ := jsondata.Lookup(doc, "/code")
		if err != nil || len(b) > 65536 || parseErr != nil || result != json.Number("200") {
			return code, errors.New("Bark 未确认成功，请核对地址和设备密钥")
		}
	} else if ch.Type != "webhook" && strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		return code, errors.New("推送端点返回 HTML，请检查是否指向登录页面")
	}
	return code, nil
}
