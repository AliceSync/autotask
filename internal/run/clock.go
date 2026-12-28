package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

// One remote clock sample per task attempt. Elapsed monotonic time keeps
// later parts current without looking the time up while holding a pool slot.
type requestClock struct {
	sampled time.Time
	remote  time.Time
}

func (c requestClock) now() time.Time {
	if c.sampled.IsZero() {
		return time.Now().UTC()
	}
	return c.remote.Add(time.Since(c.sampled)).UTC()
}

var errClock = errors.New("对时响应无效，请检查 JSON 时间字段、单位和编码")

func readClock(raw []byte, rule plan.Signing) (time.Time, error) {
	root, err := jsondata.Decode(raw)
	if err != nil {
		return time.Time{}, errClock
	}
	v, ok := jsondata.Lookup(root, rule.ClockPointer)
	if !ok {
		return time.Time{}, errClock
	}
	var text string
	switch n := v.(type) {
	case string:
		text = n
	case json.Number:
		text = n.String()
	default:
		return time.Time{}, errClock
	}
	if len(text) == 0 || len(text) > 16 || text[0] < '0' || text[0] > '9' {
		return time.Time{}, errClock
	}
	stamp, err := strconv.ParseInt(text, 10, 64)
	if err != nil || stamp <= 0 {
		return time.Time{}, errClock
	}
	const end = 253402300800 // first second of year 10000
	switch rule.ClockUnit {
	case "s":
		if stamp < end {
			return time.Unix(stamp, 0).UTC(), nil
		}
	case "ms":
		if stamp < end*1000 {
			return time.UnixMilli(stamp).UTC(), nil
		}
	}
	return time.Time{}, errClock
}

func synchronize(parent context.Context, tr http.RoundTripper, target *http.Request, rule plan.Signing) (requestClock, error) {
	var result requestClock
	if rule.ClockPath == "" {
		return result, nil
	}
	endpoint, err := rule.ClockURL(target.URL)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	// Build from scratch: no cookies, authentication, query or request body.
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return result, errors.New("对时路径无效")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-store")
	info(ctx).start("clock", 0, 0, "")
	client := http.Client{Transport: tr, CheckRedirect: redirects(false)}
	resp, err := client.Do(req)
	if err != nil {
		return result, fmt.Errorf("对时失败，%w", networkError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("对时返回 HTTP %d，未发送主请求", resp.StatusCode)
	}
	const maxClock = 64 << 10
	if !identityResponse(resp) || resp.ContentLength > maxClock || len(resp.Header.Values("Content-Range")) != 0 {
		return result, errClock
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxClock+1))
	if err != nil || len(raw) > maxClock {
		return result, errClock
	}
	stamp, err := readClock(raw, rule)
	if err != nil {
		return result, err
	}
	return requestClock{sampled: time.Now(), remote: stamp}, nil
}
