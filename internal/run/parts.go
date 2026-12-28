package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"autotask/internal/plan"
)

type partPlan struct {
	msg                   *http.Request
	total, chunk          int64
	etag, protocol, media string
}

var errRange = errors.New("分片范围、长度或文件版本已变化，已停止合并")

func identityResponse(resp *http.Response) bool {
	e := resp.Header.Values("Content-Encoding")
	return !resp.Uncompressed && (len(e) == 0 || (len(e) == 1 && strings.EqualFold(e[0], "identity")))
}
func strongETag(h http.Header) string {
	v := h.Get("ETag")
	if len(h.Values("ETag")) != 1 || len(v) < 2 || len(v) > 1024 || v[0] != '"' || v[len(v)-1] != '"' {
		return ""
	}
	for i := 1; i < len(v)-1; i++ {
		if v[i] < 0x21 || v[i] == '"' || v[i] == 0x7f {
			return ""
		}
	}
	return v
}
func exactRange(resp *http.Response, start, end, total int64) bool {
	want := fmt.Sprintf("bytes %d-%d/%d", start, end, total)
	return len(resp.Header.Values("Content-Range")) == 1 && strings.EqualFold(resp.Header.Get("Content-Range"), want) &&
		(resp.ContentLength < 0 || resp.ContentLength == end-start+1) && identityResponse(resp) &&
		!strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "multipart/")
}

// A one-byte GET both tests actual Range support and discovers the version.
// If ignored, the 200 response is already the entire file and is reused.
func probeFile(client *http.Client, msg *http.Request, req plan.Transfer, limit int64) (*http.Response, *partPlan, string, error) {
	probe := msg.Clone(msg.Context())
	probe.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(probe)
	if err != nil {
		return nil, nil, "", networkError(err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil, "服务端返回整文件，已复用本次响应", nil
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 400, 405, 416, 501:
		return nil, nil, "服务端不接受 Range，已改用整文件请求", nil
	case http.StatusPartialContent:
	default:
		return nil, nil, "", fmt.Errorf("分片探测返回 HTTP %d，未保存", resp.StatusCode)
	}
	_, length, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	total, e := strconv.ParseInt(length, 10, 64)
	if !ok || e != nil || total < 1 || !exactRange(resp, 0, 0, total) {
		return nil, nil, "", errRange
	}
	if !matchesMedia(resp.Header, req.MediaType) {
		return nil, nil, "", errMedia
	}
	if total > limit {
		return nil, nil, "", errSize
	}
	if n, e := io.Copy(io.Discard, io.LimitReader(resp.Body, 2)); e != nil || n != 1 {
		return nil, nil, "", errPartial
	}
	etag := strongETag(resp.Header)
	chunk := int64(req.ChunkMB) << 20
	if total <= chunk {
		return nil, nil, "文件不大于单片大小，已使用整文件请求", nil
	}
	if etag == "" && req.SHA256 == "" && req.RangePolicy != "range" {
		return nil, nil, "缺少强 ETag 和预期 SHA-256，为避免混合版本已改用单连接", nil
	}
	// Reuse only the final same-origin URL accepted by the redirect policy.
	// A second redirect during a split must never switch the representation.
	base := resp.Request.Clone(msg.Context())
	base.Header.Del("Range")
	return nil, &partPlan{msg: base, total: total, chunk: chunk, etag: etag, protocol: resp.Proto, media: req.MediaType}, "", nil
}

func (p *partPlan) write(ctx context.Context, client *http.Client, req plan.Transfer, work *staging) (string, error) {
	f := work.file
	count := int((p.total + p.chunk - 1) / p.chunk)
	progress := info(ctx)
	progress.start("parts", p.total, count, "")
	if err := f.Truncate(p.total); err != nil {
		return "", errWriteFile
	}
	transport := &http.Client{Transport: client.Transport, CheckRedirect: redirects(false)}
	group, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(req.Connections, count) {
		wg.Go(func() {
			defer func() {
				if recover() != nil {
					cancel(errors.New("分片执行异常，已停止下载"))
				}
			}()
			for group.Err() == nil {
				i := next.Add(1) - 1
				if i >= int64(count) {
					return
				}
				start := i * p.chunk
				end := min(start+p.chunk, p.total) - 1
				size := end - start + 1
				if work.valid(group, i, start, size) {
					progress.reused(size)
					continue
				}
				if err := p.fetch(group, transport, f, start, end, req.PartRetries); err != nil {
					cancel(fmt.Errorf("第 %d 片失败，%w", i+1, err))
					return
				}
				if err := work.mark(group, i, start, size); err != nil {
					cancel(err)
					return
				}
				progress.count(0, 1, 0)
			}
		})
	}
	wg.Wait()
	if err := context.Cause(group); err != nil {
		return "", err
	}
	// Hash in file order, never the completion order of parallel writers.
	return hashFile(ctx, f, p.total)
}

func (p *partPlan) fetch(ctx context.Context, client *http.Client, f *os.File, start, end int64, retries int) error {
	progress := info(ctx)
	for attempt := 0; ; attempt++ {
		n, retry, err := p.once(ctx, client, f, start, end)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retry || attempt >= retries {
			return err
		}
		// Only this part is overwritten. Completed ranges remain untouched.
		progress.count(-n, 0, 1)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After((250 * time.Millisecond) << attempt):
		}
	}
}

func (p *partPlan) once(ctx context.Context, client *http.Client, f *os.File, start, end int64) (int64, bool, error) {
	req := p.msg.Clone(ctx)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if p.etag != "" {
		req.Header.Set("If-Range", p.etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		retry := !errors.Is(err, errNetwork) && !errors.Is(err, errProtocol) && !errors.Is(err, errRedirect)
		return 0, retry, networkError(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 408, 500, 502, 503, 504:
		return 0, resp.Header.Get("Retry-After") == "", fmt.Errorf("服务端返回 HTTP %d", resp.StatusCode)
	case 206:
	case 200, 412, 416:
		return 0, false, errRange
	default:
		return 0, false, fmt.Errorf("服务端返回 HTTP %d", resp.StatusCode)
	}
	if !matchesMedia(resp.Header, p.media) {
		return 0, false, errMedia
	}
	if !exactRange(resp, start, end, p.total) || (p.etag != "" && strongETag(resp.Header) != p.etag) {
		return 0, false, errRange
	}
	w := countedWriter{io.NewOffsetWriter(f, start), info(ctx)}
	size := end - start + 1
	n, err := io.Copy(w, io.LimitReader(resp.Body, size))
	if err != nil || n != size {
		var disk *os.PathError
		if errors.As(err, &disk) {
			return n, false, errWriteFile
		}
		return n, true, errPartial
	}
	// Test for an oversized chunked response without ever writing past end.
	if extra, e := io.Copy(io.Discard, io.LimitReader(resp.Body, 1)); extra != 0 || e != nil {
		return n, false, errRange
	}
	return n, false, nil
}
