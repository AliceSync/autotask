package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"autotask/internal/plan"
)

var (
	errSize      = errors.New("文件超过下载大小上限")
	errPartial   = errors.New("下载不完整，未发布文件")
	errWriteFile = errors.New("下载中断或文件写入失败")
)

// receiveStream is shared by one-shot downloads and encrypted snapshots.
// Untrusted lengths never cause a proportional allocation.
func receiveStream(ctx context.Context, resp *http.Response, f *os.File, limit int64) (int64, string, error) {
	if resp.ContentLength > limit {
		return 0, "", errSize
	}
	h := sha256.New()
	n, err := io.Copy(countedWriter{io.MultiWriter(f, h), info(ctx)}, io.LimitReader(resp.Body, limit+1))
	if ctx.Err() != nil {
		return 0, "", ctx.Err()
	}
	if n > limit {
		return 0, "", errSize
	}
	if err != nil {
		return 0, "", errWriteFile
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return 0, "", errPartial
	}
	info(ctx).count(0, 1, 0)
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func (r Runner) fetchFile(ctx context.Context, client *http.Client, msg *http.Request, req plan.Transfer) (Result, error) {
	var out Result
	if err := plan.CheckFilename(req.SaveAs); err != nil {
		return out, err
	}
	if err := req.ValidateParts(); err != nil {
		return out, err
	}
	if req.MaxMB < 1 || req.MaxMB > 4096 {
		return out, errors.New("下载大小上限无效")
	}
	limit := int64(req.MaxMB) << 20
	root, err := os.OpenRoot(r.Downloads)
	if err != nil {
		return out, errors.New("无法打开下载目录")
	}
	defer root.Close()
	if !req.Replace {
		if _, e := root.Lstat(req.SaveAs); !errors.Is(e, os.ErrNotExist) {
			return out, errors.New("同名文件已存在或不可用，未覆盖")
		}
	}
	var size int64
	var sum string
	var stream *http.Response
	var fallback string
	var parts *partPlan
	if req.Connections > 1 {
		info(ctx).start("probe", 0, 0, "")
		stream, parts, fallback, err = probeFile(client, msg, req, limit)
		if err != nil {
			return out, err
		}
	}
	if stream != nil {
		defer stream.Body.Close()
	}
	if parts != nil {
		partial, e := plan.MatchStatus(req.Expect, 206)
		complete, _ := plan.MatchStatus(req.Expect, 200)
		if e != nil || (!partial && !complete) {
			return out, errors.New("分片响应不符合成功状态码条件")
		}
	}
	work, err := stageDownload(root, req, parts)
	if err != nil {
		return out, err
	}
	defer work.close()
	file, name := work.file, work.name
	if parts != nil {
		out.HTTPStatus = http.StatusPartialContent
		out.Protocol = parts.protocol
		size = parts.total
		sum, err = parts.write(ctx, client, req, work)
	} else {
		if stream == nil {
			stream, err = client.Do(msg)
			if err != nil {
				return out, networkError(err)
			}
			defer stream.Body.Close()
		}
		out.HTTPStatus = stream.StatusCode
		out.Protocol = stream.Proto
		match, e := plan.MatchStatus(req.Expect, stream.StatusCode)
		if e != nil {
			return out, e
		}
		if !match {
			return out, fmt.Errorf("状态码 %d 不符合预期，未保存", stream.StatusCode)
		}
		if msg.Header.Get("Range") == "" && (stream.StatusCode == 206 || stream.Header.Get("Content-Range") != "") {
			return out, errors.New("收到意外的部分内容，未作为完整文件保存")
		}
		if req.Signed {
			if err := validateCiphertext(stream); err != nil {
				return out, err
			}
		}
		if req.Connections > 1 && !identityResponse(stream) {
			return out, errors.New("整文件回退收到非原始编码，已停止")
		}
		info(ctx).start("single", stream.ContentLength, 1, fallback)
		size, sum, err = receiveStream(ctx, stream, file, limit)
		stream.Body.Close()
	}
	if err != nil {
		return out, err
	}
	if req.Signed && size <= 28 {
		return out, errCipherLength
	}
	if req.SHA256 != "" && !strings.EqualFold(sum, req.SHA256) {
		work.keep = false
		return out, errors.New("SHA-256 校验不匹配，已丢弃临时文件")
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if file.Sync() != nil || file.Close() != nil {
		return out, errWriteFile
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if req.Replace {
		err = root.Rename(name, req.SaveAs)
	} else {
		// Atomic no-clobber, including if another job won after our check.
		err = root.Link(name, req.SaveAs)
	}
	if errors.Is(err, os.ErrExist) {
		return out, errors.New("同名文件已存在，未覆盖")
	}
	if err != nil {
		return out, errors.New("发布文件失败，请检查权限和目标类型")
	}
	work.keep = false
	if req.Resume && parts == nil && archiveID.MatchString(req.TaskID) {
		_ = dropCheckpoint(root, req.TaskID)
	}
	if d, e := root.Open("."); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	out.SHA256 = sum
	out.Size = size
	out.File = req.SaveAs
	out.Summary = fmt.Sprintf("已保存 %s · %d 字节", req.SaveAs, size)
	if req.Signed {
		out.Summary += " · 原始密文，未解密"
	}
	return out, nil
}
