package core

import (
	"context"
	"errors"
	"slices"
	"sync"

	"autotask/internal/plan"
	"autotask/internal/run"
)

// An unset option uses the startup default. Saving one switch must not
// persist unrelated command-line defaults or the absence of a build feature.
type permissionChoices struct {
	Revision   int   `json:"revision"`
	Exec       *bool `json:"exec,omitempty"`
	Private    *bool `json:"private,omitempty"`
	LocalProxy *bool `json:"localProxy,omitempty"`
	UTLS       *bool `json:"utls,omitempty"`
}

type Permissions struct {
	plan.Capabilities
	Revision  int  `json:"revision"`
	UTLSBuilt bool `json:"utlsBuilt"`
}

func (p permissionChoices) effective(initial plan.Capabilities) Permissions {
	c := initial
	if p.Exec != nil {
		c.Exec = *p.Exec
	}
	if p.Private != nil {
		c.Private = *p.Private
	}
	if p.LocalProxy != nil {
		c.LocalProxy = *p.LocalProxy
	}
	if p.UTLS != nil {
		c.UTLS = initial.UTLS && *p.UTLS
	}
	return Permissions{Capabilities: c, Revision: p.Revision, UTLSBuilt: initial.UTLS}
}

// Engine.mu protects the policy and publication of each new grant. A job
// retains the grants it had on admission. Re-enabling a switch creates a new
// grant instead of restoring access to a previously queued job or delivery.
var errRevoked = errors.New("运行权限已收回，操作已取消")

type grant struct {
	ctx    context.Context
	revoke context.CancelFunc
}

func (g *grant) set(on bool) {
	if on && g.ctx == nil {
		g.ctx, g.revoke = context.WithCancel(context.Background())
	} else if !on && g.ctx != nil {
		g.revoke()
		*g = grant{}
	}
}

func (g grant) live() bool { return g.ctx != nil && g.ctx.Err() == nil }

// Start watching only when a checked address needs this permission. Public
// requests can continue when an unrelated network permission is withdrawn.
func (g grant) watch(ctx context.Context, stop context.CancelCauseFunc) func() bool {
	listen := sync.OnceFunc(func() {
		unsubscribe := context.AfterFunc(g.ctx, func() { stop(errRevoked) })
		context.AfterFunc(ctx, func() { unsubscribe() })
	})
	return func() bool {
		if g.ctx == nil || ctx.Err() != nil {
			return false
		}
		listen()
		if !g.live() {
			stop(errRevoked)
			return false
		}
		return true
	}
}

type accessScope struct {
	exec, utls     bool
	private, proxy grant
}

func (s *accessScope) apply(c plan.Capabilities) {
	s.exec, s.utls = c.Exec, c.UTLS
	s.private.set(c.Private)
	// Either option is sufficient for an explicitly chosen loopback proxy.
	s.proxy.set(c.Private || c.LocalProxy)
}

func (s accessScope) bind(base executor, ctx context.Context, stop context.CancelCauseFunc) executor {
	r, ok := base.(run.Runner)
	if !ok {
		return base
	}
	r.AllowExec, r.DisableUTLS = s.exec, !s.utls
	r.AllowPrivate, r.AllowLocalProxy = s.private.live(), s.proxy.live()
	private, proxy := s.private.watch(ctx, stop), s.proxy.watch(ctx, stop)
	r.AuthorizeLocal = func(loopbackProxy bool) bool {
		if loopbackProxy {
			return proxy()
		}
		return private()
	}
	return r
}

// Called with the engine locked. Recheck the bound route, not a new set of
// instance defaults. Hostnames are also checked after actual resolution.
func forbidden(a plan.Action, c plan.Capabilities) bool {
	if a.Program != nil && !c.Exec {
		return true
	}
	if a.Network != nil && run.CheckNetwork(*a.Network, c) != nil {
		return true
	}
	if a.Auth != nil && a.Auth.Exchange != nil && run.CheckHost(a.Auth.Exchange.URL, c.Private) != nil {
		return true
	}
	if r := a.Request; r != nil {
		return r.TLS != "" && r.TLS != "standard" && !c.UTLS || run.CheckHost(r.URL, c.Private) != nil
	}
	return false
}

// Only offer a shortcut if changing that single switch would make this task
// ready. In particular, prefer the loopback proxy exception to LAN access.
// The check is entirely local and never modifies the active permissions.
func (e *Engine) blockedPermission(t plan.Task) string {
	c := e.permissions.Capabilities
	if t.Action.Program != nil && !c.Exec {
		c.Exec = true
		if e.readyWith(t, c) == nil {
			return "exec"
		}
		return ""
	}
	if r := t.Action.Request; r != nil && r.TLS != "standard" && !c.UTLS {
		c.UTLS = true
		if e.readyWith(t, c) == nil {
			return "utls"
		}
		return ""
	}
	if t.Action.UsesNetwork() && !c.Private {
		if !c.LocalProxy {
			proxy := c
			proxy.LocalProxy = true
			if e.readyWith(t, proxy) == nil {
				return "localProxy"
			}
		}
		c.Private = true
		if e.readyWith(t, c) == nil {
			return "private"
		}
	}
	return ""
}

func (e *Engine) SetPermission(name string, enabled bool, revision int) (Permissions, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if revision != e.permissions.Revision {
		return Permissions{}, ErrConflict
	}
	if revision < 0 || revision >= 1<<53-2 {
		return Permissions{}, errors.New("权限版本号无效")
	}
	s := e.state.clone()
	switch name {
	case "exec":
		s.Permissions.Exec = &enabled
	case "private":
		s.Permissions.Private = &enabled
	case "localProxy":
		s.Permissions.LocalProxy = &enabled
	case "utls":
		if !e.permissions.UTLSBuilt {
			return Permissions{}, errors.New("标准版未内置 uTLS")
		}
		s.Permissions.UTLS = &enabled
	default:
		return Permissions{}, errors.New("权限名称无效")
	}
	s.Permissions.Revision++
	if err := e.commit(s); err != nil {
		return Permissions{}, err
	}
	e.permissions = s.Permissions.effective(e.runner.Capabilities())
	e.scope.apply(e.permissions.Capabilities)
	if !enabled {
		for _, j := range e.active {
			if !forbidden(j.task.Action, e.permissions.Capabilities) {
				continue
			}
			j.stop(errRevoked)
			if i := slices.Index(e.queue, j); i >= 0 {
				e.queue = slices.Delete(e.queue, i, i+1)
				e.complete(j, run.Result{}, "cancelled", errRevoked)
			}
		}
	}
	e.cond.Broadcast()
	return e.permissions, nil
}
