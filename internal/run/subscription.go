package run

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"autotask/internal/entries"
	"autotask/internal/plan"
)

// Validators and the normalized batch are transient. Only the engine, which
// owns the subscription transaction, may decide to retain them (encrypted).
type Validators struct {
	Source   string `json:"source"`
	ETag     string `json:"etag,omitempty"`
	Modified string `json:"modified,omitempty"`
}

type Poll struct {
	entries.Batch
	Validators Validators
}

type EntryStats struct {
	Format     string `json:"format"`
	Total      int    `json:"total"`
	Matched    int    `json:"matched"`
	Added      int    `json:"added"`
	Duplicates int    `json:"duplicates"`
	Baseline   bool   `json:"baseline,omitempty"`
	Unchanged  bool   `json:"unchanged,omitempty"`
}

type validatorsKey struct{}

func WithValidators(ctx context.Context, v Validators) context.Context {
	return context.WithValue(ctx, validatorsKey{}, v)
}

func etag(s string) string {
	q := strings.TrimPrefix(s, "W/")
	if len(s) > 1024 || len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return ""
	}
	for _, r := range q[1 : len(q)-1] {
		if r < 0x21 || r > 0x7e || r == '"' {
			return ""
		}
	}
	return s
}

func httpDate(s string) string {
	if t, err := http.ParseTime(s); err == nil {
		return t.UTC().Format(http.TimeFormat)
	}
	return ""
}

func collect(client *http.Client, msg *http.Request, a plan.Action) (Result, error) {
	var out Result
	if err := a.ValidateCollection(); err != nil {
		return out, err
	}
	msg.Header.Set("Accept-Encoding", "gzip, identity")
	if msg.Header.Get("Accept") == "" {
		accept := "application/atom+xml, application/rss+xml, application/feed+json, application/json, application/xml, text/xml, */*;q=0.1"
		if a.Processor.Type == "json-list" {
			accept = "application/json, */*;q=0.1"
		}
		msg.Header.Set("Accept", accept)
	}
	// Scope conditional requests to the actual expanded URL and headers,
	// including authorization. Do not carry validators across redirects.
	hash := sha256.New()
	// A changing nonce must not break conditional GET. Scope the validators
	// to the actual signing key and public rule, never the generated headers.
	if auth := a.Auth; auth != nil {
		hash = hmac.New(sha256.New, []byte(auth.Value))
		json.NewEncoder(hash).Encode(auth)
		if auth.AWS != nil {
			json.NewEncoder(hash).Encode([]string{auth.AWS.Access, auth.AWS.Session})
		}
		if auth.Exchange != nil {
			json.NewEncoder(hash).Encode(auth.Exchange.Refresh)
		}
	}
	if id := a.Identity; id != nil {
		json.NewEncoder(hash).Encode(id.Cert)
	}
	if a.Network != nil {
		json.NewEncoder(hash).Encode(a.Network)
	}
	json.NewEncoder(hash).Encode([]any{msg.URL.String(), msg.Header})
	source := hex.EncodeToString(hash.Sum(nil))
	prev, _ := msg.Context().Value(validatorsKey{}).(Validators)
	conditional := false
	if !a.Request.Follow && prev.Source == source {
		if tag := etag(prev.ETag); tag != "" {
			msg.Header.Set("If-None-Match", tag)
			conditional = true
		}
		if date := httpDate(prev.Modified); date != "" {
			msg.Header.Set("If-Modified-Since", date)
			conditional = true
		}
	}
	resp, err := client.Do(msg)
	if err != nil {
		return out, networkError(err)
	}
	defer resp.Body.Close()
	out.Protocol = resp.Proto
	out.HTTPStatus = resp.StatusCode
	out.Summary = fmt.Sprintf("%s · %d", resp.Proto, resp.StatusCode)
	if resp.StatusCode == http.StatusNotModified && conditional {
		out.Subscription = &EntryStats{Unchanged: true}
		out.Summary = "HTTP 304 · 订阅未更新"
		return out, nil
	}
	if resp.StatusCode != 200 || len(resp.Header.Values("Content-Range")) > 0 {
		return out, errors.New("订阅要求完整的 HTTP 200 响应，或有效条件请求返回 304")
	}
	data, err := readFeedBody(resp)
	if err != nil {
		return out, err
	}
	out.Size = int64(len(data))
	b, err := entries.Parse(data, resp.Request.URL.String(), *a.Processor, *a.Output)
	if err != nil {
		return out, err
	}
	next := Validators{Source: source}
	if !a.Request.Follow {
		if len(resp.Header.Values("ETag")) == 1 {
			next.ETag = etag(resp.Header.Get("ETag"))
		}
		if len(resp.Header.Values("Last-Modified")) == 1 {
			next.Modified = httpDate(resp.Header.Get("Last-Modified"))
		}
	}
	out.Poll = &Poll{Batch: b, Validators: next}
	return out, nil
}

// Read and validate a single member. Apply the byte budget independently to
// the wire representation and expanded content. Never decompress archives.
func readFeedBody(resp *http.Response) ([]byte, error) {
	tooLarge := errors.New("订阅传输或解压后超过 2 MiB")
	encoded := resp.Header.Values("Content-Encoding")
	compressed := !resp.Uncompressed && len(encoded) == 1 && strings.EqualFold(encoded[0], "gzip")
	if !compressed && !identityResponse(resp) {
		return nil, errors.New("订阅只接受未压缩或单层 gzip 响应")
	}
	if resp.ContentLength > entries.MaxBytes {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, entries.MaxBytes+1))
	if err != nil {
		return nil, errors.New("读取订阅失败")
	}
	if len(data) > entries.MaxBytes {
		return nil, tooLarge
	}
	if !compressed {
		return data, nil
	}
	invalid := errors.New("订阅 gzip 数据不完整、有额外内容或校验失败")
	raw := bytes.NewReader(data)
	r, err := gzip.NewReader(raw)
	if err != nil {
		return nil, invalid
	}
	defer r.Close()
	r.Multistream(false)
	text, err := io.ReadAll(io.LimitReader(r, entries.MaxBytes+1))
	if len(text) > entries.MaxBytes {
		return nil, tooLarge
	}
	if err != nil || raw.Len() != 0 {
		return nil, invalid
	}
	return text, nil
}
