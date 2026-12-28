package plan

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type Variables struct {
	Time          time.Time
	TaskID, RunID string
	Event         Event
	Overrides     map[string]string
	Secrets       func(string) (string, bool)
}

var (
	tokenRE      = regexp.MustCompile(`\{\{(?:(url|path|json):)?(secret\.)?([a-zA-Z_][a-zA-Z0-9_]{0,47})\}\}`)
	onlySecretRE = regexp.MustCompile(`^(?:(?:Bearer|Basic|Token) )?\{\{secret\.[a-zA-Z_][a-zA-Z0-9_]{0,47}\}\}$`)
)

func onlySecret(s string) bool { return onlySecretRE.MatchString(s) }
func hasSecret(s string) bool {
	return strings.Contains(s, "{{secret.") || strings.Contains(s, ":secret.")
}
func Builtin(key string) bool {
	switch key {
	case "now", "date", "unix", "task_id", "run_id", "event", "event_data":
		return true
	}
	return false
}
func (s Spec) SecretNames() []string {
	var fields []string
	if b := s.Action.Auth; b != nil {
		fields = append(fields, b.SecretRef)
		if b.Exchange != nil {
			fields = append(fields, b.Exchange.RefreshRef)
		}
		if b.AWS != nil {
			fields = append(fields, b.AWS.AccessRef, b.AWS.SessionRef)
		}
	}
	if id := s.Action.Identity; id != nil {
		fields = append(fields, id.CertRef, id.KeyRef)
	}
	if r := s.Action.Request; r != nil {
		fields = append(fields, r.Body)
		for _, h := range r.Headers {
			fields = append(fields, h.Value)
		}
	}
	if p := s.Action.Program; p != nil {
		fields = append(fields, p.Stdin)
	}
	keys := map[string]bool{}
	for _, field := range fields {
		if !hasSecret(field) {
			continue
		}
		for _, m := range tokenRE.FindAllStringSubmatch(field, -1) {
			if m[2] != "" {
				keys[m[3]] = true
			}
		}
	}
	names := []string{}
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
func (s Spec) CheckOverrides(values map[string]string) error {
	for k, v := range values {
		if _, ok := s.Params[k]; !ok || len(v) > 16384 || strings.ContainsRune(v, 0) {
			return errors.New("只能覆盖已声明的参数，值最多 16 KiB 且不能包含空字节")
		}
	}
	return nil
}

// Render creates a new action. Values are expanded once, so data cannot
// introduce another template, change the executable or edit a script.
func (s Spec) Render(v Variables) (Action, error) {
	if err := s.CheckOverrides(v.Overrides); err != nil {
		return Action{}, err
	}
	if t, err := s.Trigger.Parse(); err == nil {
		v.Time = v.Time.In(t.zone)
	}
	values := map[string]string{
		"now": v.Time.Format(time.RFC3339), "date": v.Time.Format(time.DateOnly), "unix": fmt.Sprint(v.Time.Unix()),
		"task_id": v.TaskID, "run_id": v.RunID, "event": v.Event.Name, "event_data": v.Event.Data,
	}
	for k, val := range s.Params {
		values[k] = val
	}
	for k, val := range v.Overrides {
		values[k] = val
	}
	var problem error
	budget := 2 << 20
	expand := func(raw string) string {
		if problem != nil {
			return ""
		}
		result := tokenRE.ReplaceAllStringFunc(raw, func(tok string) string {
			if problem != nil {
				return ""
			}
			m := tokenRE.FindStringSubmatch(tok)
			k := m[3]
			value, ok := values[k]
			if m[2] != "" {
				ok = false
				if v.Secrets != nil {
					value, ok = v.Secrets(k)
				}
			}
			if !ok {
				problem = fmt.Errorf("变量 %s%s 未定义", m[2], k)
				return ""
			}
			switch m[1] {
			case "json":
				b, _ := json.Marshal(value)
				value = string(b)
			case "url":
				value = url.QueryEscape(value)
			case "path":
				value = url.PathEscape(value)
			}
			budget -= len(value)
			if budget < 0 {
				problem = errors.New("参数展开后的数据过大")
				return ""
			}
			return value
		})
		return result
	}
	a := s.Action
	if a.Auth != nil {
		b := a.Auth.clone()
		b.Value = expand(b.SecretRef)
		if b.Exchange != nil {
			b.Exchange.Refresh = expand(b.Exchange.RefreshRef)
		}
		if b.AWS != nil {
			b.AWS.Access = expand(b.AWS.AccessRef)
			b.AWS.Session = expand(b.AWS.SessionRef)
		}
		a.Auth = &b
	}
	if a.Identity != nil {
		id := *a.Identity
		id.Cert = expand(id.CertRef)
		id.Key = expand(id.KeyRef)
		a.Identity = &id
	}
	if a.Output != nil {
		out := *a.Output
		out.SaveAs = expand(out.SaveAs)
		a.Output = &out
	}
	if a.Event != nil {
		e := *a.Event
		e.Data = expand(e.Data)
		if len(e.Data) > 16384 {
			return Action{}, errors.New("事件数据不能超过 16 KiB")
		}
		a.Event = &e
	}
	if a.Program != nil {
		p := *a.Program
		p.Args = slices.Clone(p.Args)
		for i, arg := range p.Args {
			p.Args[i] = expand(arg)
			if len(p.Args[i]) > 65536 || strings.ContainsRune(p.Args[i], 0) {
				return Action{}, errors.New("展开后的参数过长或含空字节")
			}
		}
		p.Stdin = expand(p.Stdin)
		a.Program = &p
	}
	if a.Request != nil {
		r := *a.Request
		if a.Destination() == "archive" {
			// Bind rotation to the unexpanded request and key references.
			// Never put a secret value (or a hash of it) in the receipt.
			params := make(map[string]string, len(s.Params))
			for name := range s.Params {
				params[name] = values[name]
			}
			profile, _ := json.Marshal([]any{s.Action.Request, s.Action.Auth, s.Action.Identity, params})
			r.ArchiveScope = fmt.Sprintf("%x", sha256.Sum256(profile))
		}
		r.Extract = s.Policy.JSONPointer
		r.TaskID, r.RunID = v.TaskID, v.RunID
		r.URL = expand(r.URL)
		r.Body = expand(r.Body)
		r.Contains = expand(r.Contains)
		r.Headers = slices.Clone(r.Headers)
		total := 0
		for i, h := range r.Headers {
			r.Headers[i].Value = expand(h.Value)
			total += len(h.Name) + len(r.Headers[i].Value)
			if !ValidHeaderValue(r.Headers[i].Value) || total > 65536 {
				return Action{}, errors.New("展开后的请求头包含控制字符或过长")
			}
		}
		if problem == nil {
			target, err := CheckURL(r.URL)
			if err != nil {
				return Action{}, err
			}
			if b := a.Auth; b != nil && b.Signing != nil && b.Signing.ClockPath != "" {
				if _, err := b.Signing.ClockURL(target); err != nil {
					return Action{}, err
				}
			}
			if a.Destination() == "archive" {
				if err := CheckArchiveName(a.Output.SaveAs); err != nil {
					return Action{}, err
				}
			}
			if a.Destination() == "file" {
				if err := CheckFilename(a.Output.SaveAs); err != nil {
					return Action{}, err
				}
			}
		}
		a.Request = &r
	}
	if problem != nil {
		return Action{}, problem
	}
	return a, nil
}
