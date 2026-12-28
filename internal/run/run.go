// Package run executes an already validated and expanded action.
package run

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"autotask/internal/plan"
)

type Runner struct {
	certificate     *tls.Certificate
	AllowLocalProxy bool
	DisableUTLS     bool
	// AuthorizeLocal observes the first use of each local address class.
	AuthorizeLocal func(loopbackProxy bool) bool
	route          plan.Network
	resolver       *lookupCache
	AllowExec      bool
	AllowPrivate   bool
	Downloads      string
	Archives       string
	Pool           *DownloadPool
	Roots          *x509.CertPool // nil uses system roots
}

func (r Runner) Capabilities() plan.Capabilities {
	return plan.Capabilities{Exec: r.AllowExec, Private: r.AllowPrivate, UTLS: HasUTLS && !r.DisableUTLS, LocalProxy: r.AllowLocalProxy}
}

type Result struct {
	Subscription *EntryStats `json:"subscription,omitempty"`
	Poll         *Poll       `json:"-"`
	Summary      string      `json:"summary,omitempty"`
	Output       string      `json:"output,omitempty"`
	HTTPStatus   int         `json:"httpStatus,omitempty"`
	Protocol     string      `json:"protocol,omitempty"`
	ExitCode     *int        `json:"exitCode,omitempty"`
	Size         int64       `json:"size,omitempty"`
	SHA256       string      `json:"sha256,omitempty"`
	File         string      `json:"file,omitempty"`
	Payload      string      `json:"-"`
	Transfer     *Transfer   `json:"transfer,omitempty"`
	Event        *plan.Event `json:"-"`
}

func (r Runner) Do(ctx context.Context, a plan.Action) (out Result, err error) {
	if a.IsFile() {
		p := info(ctx)
		if p == nil {
			p = &Progress{}
			ctx = WithProgress(ctx, p)
		}
		p.Reset()
		defer func() { out.Transfer = p.Snapshot() }()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	switch a.Type {
	case "event":
		return Result{Summary: fmt.Sprintf("发出事件 %s", a.Event.Name), Event: a.Event}, nil
	case "command", "script":
		if !r.AllowExec {
			return Result{}, errors.New("当前实例禁止本机执行")
		}
		return r.program(ctx, a.Type, *a.Program, a.Network)
	case "http":
		if a.Request == nil {
			return Result{}, errors.New("缺少请求配置")
		}
		return r.request(ctx, a)
	default:
		return Result{}, errors.New("未知操作")
	}
}

func Clip(s string, n int) string {
	if len(s) <= n {
		return strings.ToValidUTF8(s, "�")
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.ToValidUTF8(s[:n], "�") + "\n…（仅保留前段）"
}
