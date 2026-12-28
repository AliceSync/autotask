package web

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"autotask/internal/capture"
	"autotask/internal/core"
	"autotask/internal/entries"
	"autotask/internal/plan"
	"autotask/internal/run"
)

type revision struct {
	Revision int `json:"revision"`
}

func (s *Server) routes() {
	handle := s.mux.HandleFunc
	e := s.engine
	handle("POST /api/login", s.login)
	handle("POST /api/logout", s.logout)
	handle("GET /api/state", s.state)
	handle("POST /api/notifications/test", func(w http.ResponseWriter, r *http.Request) {
		var x core.TestPushInput
		if !decode(w, r, &x) {
			return
		}
		v, err := e.TestPush(r.Context(), x)
		reply(w, 200, v, err)
	})
	handle("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var x core.Settings
		if !decode(w, r, &x) {
			return
		}
		saved, err := e.SetSettings(x)
		reply(w, 200, saved, err)
	})
	handle("PUT /api/permissions/{name}", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Revision *int  `json:"revision"`
			Enabled  *bool `json:"enabled"`
		}
		if !decode(w, r, &v) {
			return
		}
		if v.Revision == nil || *v.Revision < 0 || v.Enabled == nil {
			problem(w, 400, "请提供权限版本和开关状态")
			return
		}
		saved, err := e.SetPermission(r.PathValue("name"), *v.Enabled, *v.Revision)
		reply(w, 200, saved, err)
	})
	handle("PUT /api/limits", func(w http.ResponseWriter, r *http.Request) {
		var v core.Limits
		if !decode(w, r, &v) {
			return
		}
		saved, err := e.SetLimits(v)
		reply(w, 200, saved, err)
	})
	handle("POST /api/pause", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Paused *bool `json:"paused"`
		}
		if !decode(w, r, &v) {
			return
		}
		if v.Paused == nil {
			problem(w, 400, "缺少暂停设置")
			return
		}
		reply(w, 200, nil, e.Pause(*v.Paused))
	})
	handle("POST /api/check", func(w http.ResponseWriter, r *http.Request) {
		var spec plan.Spec
		if !decode(w, r, &spec) {
			return
		}
		v, err := e.Inspect(spec)
		reply(w, 200, v, err)
	})
	handle("POST /api/preview-signing", func(w http.ResponseWriter, r *http.Request) {
		var rule plan.Signing
		if !decode(w, r, &rule) {
			return
		}
		preview, err := run.PreviewSigning(rule)
		reply(w, 200, preview, err)
	})
	handle("POST /api/preview", func(w http.ResponseWriter, r *http.Request) {
		var trigger plan.Trigger
		if !decode(w, r, &trigger) {
			return
		}
		times, err := trigger.Preview(time.Now(), 5)
		reply(w, 200, times, err)
	})
	handle("POST /api/preview-items", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Source    string         `json:"source"`
			Base      string         `json:"base"`
			Processor plan.Processor `json:"processor"`
			Output    plan.Output    `json:"output"`
		}
		if !decode(w, r, &v) {
			return
		}
		if v.Base == "" {
			v.Base = "https://example.invalid/feed"
		}
		b, err := entries.Parse([]byte(v.Source), v.Base, v.Processor, v.Output)
		b.Items = b.Items[:min(len(b.Items), 5)]
		reply(w, 200, b, err)
	})
	handle("GET /api/inbox", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := 1
		if q.Has("page") {
			page, _ = strconv.Atoi(q.Get("page"))
		}
		unread := q.Get("unread")
		if unread != "" && unread != "true" && unread != "false" {
			problem(w, 400, "未读过滤条件不正确")
			return
		}
		view, err := e.Inbox(q.Get("task"), q.Get("q"), unread == "true", page)
		reply(w, 200, view, err)
	})
	handle("POST /api/inbox/read", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			IDs  []string `json:"ids"`
			Read *bool    `json:"read"`
		}
		if !decode(w, r, &v) {
			return
		}
		reply(w, 200, nil, e.UpdateInbox(v.IDs, v.Read, false))
	})
	handle("DELETE /api/inbox", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			IDs []string `json:"ids"`
		}
		if !decode(w, r, &v) {
			return
		}
		reply(w, 200, nil, e.UpdateInbox(v.IDs, nil, true))
	})
	handle("POST /api/capture", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, capture.MaxInput))
		if err != nil {
			problem(w, 413, "导入内容超过 8 MiB 或无法读取")
			return
		}
		batch, err := capture.Parse(string(raw))
		reply(w, 200, batch, err)
	})
	handle("POST /api/definition", func(w http.ResponseWriter, r *http.Request) {
		var d plan.Definition
		if !decode(w, r, &d) {
			return
		}
		if d.Format != plan.DefinitionFormat {
			problem(w, 400, "不支持的任务文件格式")
			return
		}
		d.Task.Enabled = false
		d.Task.Defaults()
		reply(w, 200, d.Task, d.Task.Validate())
	})
	handle("POST /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		var v plan.Spec
		if !decode(w, r, &v) {
			return
		}
		task, err := e.Save("", 0, v)
		reply(w, 201, task, err)
	})
	handle("GET /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		task, err := e.Task(r.PathValue("id"))
		reply(w, 200, task, err)
	})
	handle("GET /api/tasks/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		task, err := e.Task(r.PathValue("id"))
		if err != nil {
			reply(w, 200, nil, err)
			return
		}
		task.Enabled = false
		w.Header().Set("Content-Disposition", `attachment; filename="autotask-`+task.ID+`.json"`)
		reply(w, 200, plan.Definition{Format: plan.DefinitionFormat, Task: task.Spec}, nil)
	})
	handle("PUT /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			revision
			Spec plan.Spec `json:"spec"`
		}
		if !decode(w, r, &v) {
			return
		}
		task, err := e.Save(r.PathValue("id"), v.Revision, v.Spec)
		reply(w, 200, task, err)
	})
	handle("DELETE /api/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		var v revision
		if !decode(w, r, &v) {
			return
		}
		reply(w, 200, nil, e.Delete(r.PathValue("id"), v.Revision))
	})
	handle("DELETE /api/tasks/{id}/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		var v revision
		if !decode(w, r, &v) {
			return
		}
		reply(w, 200, nil, e.ClearCheckpoint(r.PathValue("id"), v.Revision))
	})
	handle("POST /api/tasks/{id}/enabled", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			revision
			Enabled *bool `json:"enabled"`
		}
		if !decode(w, r, &v) {
			return
		}
		if v.Enabled == nil {
			problem(w, 400, "缺少计划开关")
			return
		}
		task, err := e.Toggle(r.PathValue("id"), v.Revision, *v.Enabled)
		reply(w, 200, task, err)
	})
	handle("POST /api/tasks/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			revision
			Params map[string]string `json:"params"`
		}
		if !decode(w, r, &v) {
			return
		}
		preview, err := e.PreviewRun(r.PathValue("id"), v.Revision, v.Params)
		reply(w, 200, preview, err)
	})
	handle("POST /api/tasks/{id}/run", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			revision
			Params map[string]string `json:"params"`
			Review *string           `json:"review"`
		}
		if !decode(w, r, &v) {
			return
		}
		var id string
		var err error
		if v.Review != nil {
			id, err = e.RunReviewed(r.PathValue("id"), v.Revision, v.Params, *v.Review)
		} else {
			id, err = e.Run(r.PathValue("id"), v.Revision, v.Params)
		}
		reply(w, 202, map[string]string{"id": id}, err)
	})
	handle("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		rec, err := e.Record(r.PathValue("id"))
		reply(w, 200, rec, err)
	})
	handle("POST /api/runs/{id}/verify", func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !decode(w, r, &body) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(125 * time.Second))
		reply(w, 200, nil, e.Verify(ctx, r.PathValue("id")))
	})
	handle("POST /api/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, nil, e.Cancel(r.PathValue("id")))
	})
	handle("POST /api/events", func(w http.ResponseWriter, r *http.Request) {
		var event plan.Event
		if !decode(w, r, &event) {
			return
		}
		d, err := e.Fire(event)
		reply(w, 202, d, err)
	})
	handle("PUT /api/secrets/{key}", func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Value string `json:"value"`
		}
		if !decode(w, r, &v) {
			return
		}
		reply(w, 200, nil, e.PutSecret(r.PathValue("key"), v.Value))
	})
	handle("DELETE /api/secrets/{key}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, nil, e.DeleteSecret(r.PathValue("key")))
	})
}
