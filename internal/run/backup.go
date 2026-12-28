package run

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"autotask/internal/plan"
)

// This is the self-hosted Bitwarden-go backup contract. It is separate from
// user login and vault sync. Only the signature, timestamp and nonce go on
// the wire. A whole new handshake is required on every retry.
func backupGET(ctx context.Context, base, path string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", base+path, nil)
	if err != nil {
		return nil, errors.New("备份服务地址无效")
	}
	req.Header.Set("User-Agent", "AutoTask/1.2")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-store")
	return req, nil
}
func serverClock(parent context.Context, client *http.Client, base string) (int64, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	req, err := backupGET(ctx, base, "/api/time")
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("对时失败，%w", networkError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("对时返回 HTTP %d，未请求备份", resp.StatusCode)
	}
	var clock struct {
		Timestamp int64 `json:"timestamp"`
	}
	const maxClock = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxClock+1))
	if err != nil || !identityResponse(resp) || len(raw) > maxClock || json.Unmarshal(raw, &clock) != nil || clock.Timestamp < 1 {
		return 0, errors.New("对时响应无效，未请求备份")
	}
	return clock.Timestamp, nil
}

// authorize is invoked on a fresh request for each attempt. A redirect can
// never carry these headers to a different origin. The signed adapter also
// disallows all redirection and partial transfers.
func authorize(ctx context.Context, client *http.Client, req *http.Request, a plan.Action) error {
	b := a.Auth
	if b == nil {
		return nil
	}
	if b.Value == "" {
		return errors.New("缺少认证密钥")
	}
	switch b.Type {
	case "bearer", "header":
		if !plan.ValidHeaderValue(b.Value) || len(b.Value) > 16384 {
			return errors.New("认证头的值无效")
		}
		if b.Type == "bearer" {
			req.Header.Set("Authorization", "Bearer "+b.Value)
		} else {
			req.Header.Set(b.Header, b.Value)
		}
		return nil
	case "bitwarden-go":
		base, err := plan.BackupRoot(req.URL.String())
		if err != nil {
			return err
		}
		info(ctx).start("clock", 0, 0, "")
		ts, err := serverClock(ctx, client, base)
		if err != nil {
			return err
		}
		stamp := strconv.FormatInt(ts, 10)
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return errors.New("无法生成请求随机数")
		}
		id := hex.EncodeToString(nonce[:])
		mac := hmac.New(sha256.New, []byte(b.Value))
		io.WriteString(mac, stamp+"."+id)
		req.Header.Set("X-Backup-Timestamp", stamp)
		req.Header.Set("X-Backup-Nonce", id)
		req.Header.Set("X-Backup-Signature", hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("Accept", "application/octet-stream")
		req.Header.Set("Cache-Control", "no-store")
		return nil
	default:
		return errors.New("未知认证方式")
	}
}

var errCipherLength = errors.New("备份密文长度异常，未发布")

func validateCiphertext(resp *http.Response) error {
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != 200 || err != nil || media != "application/octet-stream" || len(resp.Header.Values("Content-Type")) != 1 || !identityResponse(resp) || resp.Header.Get("Content-Range") != "" {
		return errors.New("签名备份的响应类型、状态或编码不符合协议")
	}
	return nil
}
