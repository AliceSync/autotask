// Package web serves a same-origin, loopback-only administration interface.
package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"autotask/internal/core"
)

//go:embed static/*
var assets embed.FS

type Server struct {
	engine   *core.Engine
	host     string
	version  string
	mux      *http.ServeMux
	root     [32]byte
	mu       sync.Mutex
	sessions map[[32]byte]time.Time
	failed   int
	reset    time.Time
}

func New(e *core.Engine, host, key, version string) *Server {
	s := &Server{engine: e, host: host, version: version, mux: http.NewServeMux(), root: sha256.Sum256([]byte(key)), sessions: map[[32]byte]time.Time{}}
	s.mux.HandleFunc("GET /{$}", s.asset)
	s.mux.HandleFunc("GET /{file}", s.asset)
	s.routes()
	return s
}
func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, code int, msg string) {
	jsonOut(w, code, map[string]string{"error": msg})
}
func reply(w http.ResponseWriter, code int, v any, err error) {
	if err != nil {
		switch {
		case errors.Is(err, core.ErrMissing):
			code = http.StatusNotFound
		case errors.Is(err, core.ErrBusy), errors.Is(err, core.ErrConflict), errors.Is(err, core.ErrPaused):
			code = http.StatusConflict
		case errors.Is(err, core.ErrStorage), errors.Is(err, core.ErrFull), errors.Is(err, core.ErrStopped):
			code = http.StatusServiceUnavailable
		default:
			code = http.StatusBadRequest
		}
		problem(w, code, err.Error())
		return
	}
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	jsonOut(w, code, v)
}
func decode(w http.ResponseWriter, r *http.Request, dest any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil || dec.Decode(new(any)) != io.EOF {
		problem(w, 400, "请求不是有效 JSON、含未知字段或超过 2 MiB")
		return false
	}
	return true
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
	h.Set("Cache-Control", "no-store")
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || r.Host != s.host {
		problem(w, 403, "只接受从启动地址访问的本机请求")
		return
	}
	api := strings.HasPrefix(r.URL.Path, "/api/")
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+s.host {
		problem(w, 403, "拒绝其他来源的请求")
		return
	}
	if api {
		if fetch := r.Header.Get("Sec-Fetch-Site"); fetch != "" && fetch != "same-origin" && fetch != "none" {
			problem(w, 403, "拒绝跨站请求")
			return
		}
		if r.URL.Path != "/api/login" && !s.authorized(r) {
			problem(w, 401, "请从启动终端重新登录")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			want := "application/json"
			if r.URL.Path == "/api/capture" {
				want = "text/plain"
			}
			typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if typ != want {
				problem(w, 415, "请求类型不正确")
				return
			}
		}
	} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
		problem(w, 405, "方法不允许")
		return
	}
	s.mux.ServeHTTP(w, r)
}
func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if r.URL.Path == "/" {
		name = "index.html"
	}
	kind := ""
	switch name {
	case "index.html":
		kind = "text/html"
	case "style.css":
		kind = "text/css"
	case "app.js", "editor.js", "ui.js", "subscriptions.js":
		kind = "text/javascript"
	case "favicon.svg":
		kind = "image/svg+xml"
	default:
		http.NotFound(w, r)
		return
	}
	b, err := assets.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind+"; charset=utf-8")
	w.Write(b)
}
func bearer(r *http.Request) ([32]byte, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return sha256.Sum256([]byte(tok)), ok && tok != ""
}
func (s *Server) authorized(r *http.Request) bool {
	key, ok := bearer(r)
	if !ok {
		return false
	}
	if subtle.ConstantTimeCompare(key[:], s.root[:]) == 1 {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.sessions[key]
	if !ok || time.Now().After(t) {
		delete(s.sessions, key)
		return false
	}
	return true
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var data struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &data) {
		return
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.After(s.reset) {
		s.failed = 0
		s.reset = now.Add(30 * time.Second)
	}
	if s.failed >= 8 {
		problem(w, 429, "登录尝试过多，请在 30 秒后重试")
		return
	}
	sum := sha256.Sum256([]byte(data.Token))
	if data.Token == "" || subtle.ConstantTimeCompare(sum[:], s.root[:]) != 1 {
		s.failed++
		problem(w, 401, "访问密钥不正确，请查看启动终端")
		return
	}
	s.failed = 0
	var earliest time.Time
	var oldest [32]byte
	for k, t := range s.sessions {
		if now.After(t) {
			delete(s.sessions, k)
			continue
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
			oldest = k
		}
	}
	if len(s.sessions) >= 32 {
		delete(s.sessions, oldest)
	}
	session := rand.Text() + rand.Text()
	s.sessions[sha256.Sum256([]byte(session))] = now.Add(12 * time.Hour)
	jsonOut(w, 200, map[string]string{"session": session})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	key, _ := bearer(r)
	s.mu.Lock()
	delete(s.sessions, key)
	s.mu.Unlock()
	reply(w, 200, nil, nil)
}
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	value := struct {
		core.Snapshot
		Version string `json:"version"`
	}{s.engine.Snapshot(), s.version}
	// Keep polling inexpensive when nothing has changed.
	now := value.Now
	value.Now = time.Time{}
	b, err := json.Marshal(value)
	if err != nil {
		problem(w, 500, "无法读取状态")
		return
	}
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(b))
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	value.Now = now
	jsonOut(w, 200, value)
}
