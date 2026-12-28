package core

import (
	"errors"
	"fmt"
	"slices"

	"autotask/internal/plan"
	"autotask/internal/run"
)

type Settings struct {
	Channels []plan.Channel `json:"channels,omitempty"`
	Notify   *plan.Notify   `json:"notify,omitempty"`
	Revision int            `json:"revision"`
	Network  plan.Network   `json:"network"`
}

func (s Settings) clone() Settings {
	s.Channels = slices.Clone(s.Channels)
	s.Notify = s.Notify.Clone()
	return s
}
func (s Settings) channel(id string) (plan.Channel, bool) {
	for _, c := range s.Channels {
		if c.ID == id {
			return c, true
		}
	}
	return plan.Channel{}, false
}
func (s Settings) resolveNotice(rule *plan.Notify) *plan.Notify {
	if rule == nil || rule.Mode == "" || rule.Mode == "inherit" {
		return s.Notify
	}
	return rule
}
func (s Settings) checkChannels(rule *plan.Notify) error {
	if rule != nil {
		for _, id := range rule.Channels {
			if _, ok := s.channel(id); !ok {
				return errors.New("未找到所选通知渠道，请检查实例推送设置")
			}
		}
	}
	return nil
}
func (s Settings) validate() error {
	if s.Revision < 0 || s.Revision >= 1<<53-1 {
		return errors.New("设置版本号无效")
	}
	if err := s.Network.Validate(false); err != nil {
		return err
	}
	if len(s.Channels) > 16 {
		return errors.New("每个实例最多 16 个推送渠道")
	}
	ids := map[string]bool{}
	for _, ch := range s.Channels {
		if err := ch.Validate(); err != nil {
			return err
		}
		if ids[ch.ID] {
			return errors.New("通知渠道标识重复")
		}
		ids[ch.ID] = true
	}
	if err := s.Notify.Validate(true); err != nil {
		return err
	}
	return s.checkChannels(s.Notify)
}
func (s Settings) route(a plan.Action) plan.Network {
	n := plan.Network{}
	if a.Network != nil {
		n = *a.Network
	}
	return n.Resolve(s.Network, nil)
}
func (s Settings) uses(key string) bool {
	for _, ch := range s.Channels {
		if ch.Uses(key) {
			return true
		}
	}
	return plan.RefName(s.Network.Proxy.SecretRef) == key
}

// The caller holds the engine mutex. Only references, never decrypted
// values, enter the stored settings and administrator responses.
func (e *Engine) secretValue(key string) (string, bool) {
	value, ok := e.state.Vault[key]
	if !ok {
		return "", false
	}
	raw, err := e.db.decrypt(key, value)
	return raw, err == nil
}
func (e *Engine) SetSettings(x Settings) (Settings, error) {
	v := x.clone()
	if err := v.validate(); err != nil {
		return Settings{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Settings.Revision != v.Revision {
		return Settings{}, ErrConflict
	}
	if _, err := v.Network.Bind(e.secretValue); err != nil {
		return Settings{}, err
	}
	for _, ch := range v.Channels {
		if _, err := ch.Bind(v.Network, nil, e.secretValue); err != nil {
			return Settings{}, fmt.Errorf("渠道 %s 配置有误，%w", ch.Name, err)
		}
	}
	for _, task := range e.state.Tasks {
		if err := v.checkChannels(task.Notify); err != nil {
			return Settings{}, fmt.Errorf("请先修改任务「%s」使用的通知渠道", task.Name)
		}
	}
	v.Revision++
	updated := e.state.clone()
	updated.Settings = v
	if err := e.commit(updated); err != nil {
		return Settings{}, err
	}
	return v.clone(), nil
}
func (e *Engine) checkRoute(a plan.Action, caps plan.Capabilities) error {
	route := e.state.Settings.route(a)
	if key := plan.RefName(route.Proxy.SecretRef); key != "" {
		if _, ok := e.state.Vault[key]; !ok {
			return fmt.Errorf("请先在密钥管理中添加代理凭据 %s", key)
		}
	}
	return run.CheckNetwork(route, caps)
}
