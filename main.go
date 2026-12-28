// AutoTask is a loopback-only, single-user task controller for Linux.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"autotask/internal/buildinfo"
	"autotask/internal/core"
	"autotask/internal/run"
	"autotask/internal/web"
)

var version = buildinfo.Version

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := start(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}
func accessKey(path string) (string, error) {
	if path == "" {
		return rand.Text() + rand.Text(), nil
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", errors.New("访问密钥文件应为本人所有的私有普通文件（0600）")
	}
	b, err := io.ReadAll(io.LimitReader(file, 1025))
	token := strings.TrimSpace(string(b))
	if err != nil || len(b) > 1024 || len(token) < 32 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return "", errors.New("访问密钥文件需包含至少 32 个非空白 ASCII 字符，建议使用随机值")
	}
	return token, nil
}
func start(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("autotask", flag.ContinueOnError)
	flags.SetOutput(output)
	base, _ := os.UserConfigDir()
	defaultPath := ""
	if base != "" {
		defaultPath = filepath.Join(base, "autotask")
	}
	listen := flags.String("listen", "127.0.0.1:7810", "仅允许回环 IP，端口 0 表示自动选择")
	data := flags.String("data", defaultPath, "私有数据目录")
	workers := flags.Int("workers", 4, "总任务并发数（1–16，省略则沿用网页设置）")
	downloads := flags.Int("downloads", 4, "同时下载文件数（1–16，省略则沿用网页设置）")
	connections := flags.Int("connections", 8, "下载连接总数（1–32，省略则沿用网页设置）")
	exec := flags.Bool("allow-exec", false, "本机执行的初始值（无沙箱，网页保存值优先）")
	localProxy := flags.Bool("allow-local-proxy", false, "本机代理的初始值（只允许回环代理，网页保存值优先）")
	private := flags.Bool("allow-private", false, "私网访问的初始值（含回环地址，网页保存值优先）")
	keyFile := flags.String("token-file", "", "从 0600 文件读取固定访问密钥（默认每次启动随机生成）")
	showVersion := flags.Bool("version", false, "显示版本和构建功能")
	if err := flags.Parse(args); err != nil {
		return err
	}
	buildName := "标准版"
	if run.HasUTLS {
		buildName = "uTLS 版"
	}
	if *showVersion {
		fmt.Fprintf(output, "AutoTask %s · %s\n", version, buildName)
		return nil
	}
	if flags.NArg() != 0 {
		return errors.New("不接受位置参数，请使用 -help 查看帮助")
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("-listen 仅支持回环 IP，例如 127.0.0.1:7810")
	}
	if *data == "" {
		return errors.New("没有可用的数据目录，请指定 -data")
	}
	path, err := filepath.Abs(*data)
	if err != nil {
		return err
	}
	token, err := accessKey(*keyFile)
	if err != nil {
		return err
	}
	var overrides core.Limits
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "workers":
			overrides.Workers = *workers
		case "downloads":
			overrides.Downloads = *downloads
		case "connections":
			overrides.Connections = *connections
		}
	})
	if *workers < 1 || *workers > 16 || *downloads < 1 || *downloads > 16 || *connections < 1 || *connections > 32 {
		return errors.New("总任务数和同时下载数应为 1–16，下载连接总数应为 1–32")
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("无法监听 %s，可使用 -listen 127.0.0.1:0 自动选端口。%w", *listen, err)
	}
	defer ln.Close()
	e, err := core.Open(path, core.Options{
		Limits: overrides, AllowExec: *exec, AllowPrivate: *private, AllowLocalProxy: *localProxy,
	})
	if err != nil {
		return err
	}
	addr := ln.Addr().String()
	server := &http.Server{
		Handler:           web.New(e, addr, token, version),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	view := e.Snapshot()
	limits := view.Limits
	fmt.Fprintf(output, "AutoTask %s · %s\n数据目录  %s\n并发上限  %d 项任务 · %d 个下载 · %d 条下载连接\n", version, buildName, path, limits.Workers, limits.Downloads, limits.Connections)
	if view.Capabilities.Exec {
		fmt.Fprintln(output, "注意：已允许以当前账户权限执行本机程序和脚本。")
	}
	if view.Capabilities.Private {
		fmt.Fprintln(output, "注意：内置网络请求可以访问私网和本机。")
	} else if view.Capabilities.LocalProxy {
		fmt.Fprintln(output, "已允许本机回环代理。")
	}
	if *keyFile == "" {
		fmt.Fprintf(output, "请在本机浏览器打开以下私有链接，切勿分享或记录到公共日志。\nhttp://%s/#login=%s\n", addr, token)
	} else {
		fmt.Fprintf(output, "请打开 http://%s/ 并输入文件中的访问密钥。\n", addr)
	}
	fmt.Fprintln(output, "按 Ctrl+C 安全停止服务。")
	select {
	case err = <-done:
		if closeErr := e.Close(); closeErr != nil {
			return closeErr
		}
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		// Stop the scheduler as the listener drains, so a slow HTTP request
		// cannot allow another automatic tick after an interrupt.
		drained := make(chan error, 1)
		go func() { drained <- server.Shutdown(shutdown) }()
		closeErr := e.Close()
		err = <-drained
		if err != nil {
			_ = server.Close()
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
