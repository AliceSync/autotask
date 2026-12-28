package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"autotask/internal/plan"
)

type cappedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *cappedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if left := 8193 - l.b.Len(); left > 0 {
		l.b.Write(p[:min(len(p), left)])
	}
	return len(p), nil
}

func (r Runner) program(ctx context.Context, kind string, p plan.Program, network *plan.Network) (Result, error) {
	if !filepath.IsAbs(p.Path) {
		return Result{}, errors.New("程序路径应为绝对路径")
	}
	args := p.Args
	if kind == "script" {
		switch filepath.Base(p.Path) {
		case "python", "python3":
			args = append([]string{"-I", "-c", p.Script}, args...)
		case "sh", "dash", "bash", "zsh", "ksh":
			args = append([]string{"-c", p.Script, "autotask"}, args...)
		default:
			return Result{}, errors.New("脚本解释器应为 sh、dash、bash、zsh、ksh、python 或 python3")
		}
	}
	cmd := exec.CommandContext(ctx, p.Path, args...)
	cmd.Dir = p.Dir
	if cmd.Dir == "" {
		cmd.Dir = "/"
	}
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	var session *programProxy
	if network != nil {
		var err error
		session, err = r.programRoute(ctx, *network)
		if err != nil {
			return Result{}, err
		}
		defer session.close()
		cmd.Env = append(cmd.Env, session.env()...)
	}
	cmd.Stdin = strings.NewReader(p.Stdin)
	var log cappedLog
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if p.LogOutput {
		cmd.Stdout, cmd.Stderr = &log, &log
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	var out Result
	if p.LogOutput {
		out.Output = Clip(session.mask(log.b.String()), 8192)
	}
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		out.ExitCode = &code
		out.Summary = fmt.Sprintf("退出码 %d", code)
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		if out.ExitCode != nil && *out.ExitCode != 0 {
			return out, errors.New(out.Summary)
		}
		if errors.Is(err, exec.ErrWaitDelay) {
			return out, errors.New("子进程未关闭输出流")
		}
		if errors.Is(err, os.ErrNotExist) {
			return out, errors.New("找不到程序或工作目录")
		}
		if errors.Is(err, os.ErrPermission) {
			return out, errors.New("无法访问程序或工作目录")
		}
		return out, errors.New("启动或等待程序失败")
	}
	return out, nil
}
