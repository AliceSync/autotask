package plan

import (
	"strings"
	"testing"
	"time"
)

func instant(s string) time.Time {
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return v
}
func TestCalendar(t *testing.T) {
	for _, tc := range []struct {
		t           Trigger
		after, want string
	}{
		{Trigger{Type: "cron", Cron: "*/15 8-17 * * 1-5", Zone: "Asia/Shanghai"}, "2026-12-25T09:45:50Z", "2026-12-28T00:00:00Z"},
		{Trigger{Type: "cron", Cron: "0 0 29 2 *", Zone: "UTC"}, "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"},
		{Trigger{Type: "weekly", Days: []int{2, 0}, Clock: "00:00", Zone: "UTC"}, "2026-12-26T23:59:59Z", "2026-12-27T00:00:00Z"},
		{Trigger{Type: "cron", Cron: "0 0 17 * 7", Zone: "UTC"}, "2026-12-26T23:59:59Z", "2026-12-27T00:00:00Z"},
		{Trigger{Type: "daily", Clock: "02:30", Zone: "America/New_York"}, "2026-03-08T00:00:00-05:00", "2026-03-09T02:30:00-04:00"},
		{Trigger{Type: "daily", Clock: "01:30", Zone: "America/New_York"}, "2026-11-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00"},
		{Trigger{Type: "interval", Every: 3}, "2026-01-01T23:59:59Z", "2026-01-02T00:00:02Z"},
		{Trigger{Type: "once", At: "2026-02-02T12:00:00+08:00"}, "2026-01-01T23:59:59Z", "2026-02-02T04:00:00Z"},
	} {
		got, err := tc.t.Preview(instant(tc.after), 1)
		if err != nil || len(got) != 1 || !got[0].Equal(instant(tc.want)) {
			t.Errorf("%+v got %v, %v want %v", tc.t, got, err, tc.want)
		}
	}
}
func TestBadSchedule(t *testing.T) {
	for _, v := range []string{"* * * *", "60 * * * *", "-1 1 1 * *", "*/0 * * * *", "1-2/3 2 1-0 * *", "0 0 31 2 *", "* * * 9 8", "5,,3 * * * *", "0 0 * * 1-2/"} {
		if _, err := (Trigger{Type: "cron", Cron: v}).Preview(time.Now(), 1); err == nil {
			t.Error(v)
		}
	}
	for _, tr := range []Trigger{{Type: "weekly", Clock: "09:00"}, {Type: "once", At: "2000-01-01T00:00:00Z"}, {Type: "daily", Clock: "12:80"}, {Type: "daily", Clock: "12:00", Zone: "xxx/xxx"}, {Type: "event", Event: "a b"}, {Type: "interval", Every: -1}} {
		if _, err := tr.Preview(time.Now(), 1); err == nil {
			t.Error(tr)
		}
	}
}
func TestOnceWireFormat(t *testing.T) {
	for _, at := range []string{"2031-01-02T01:10:22+24:00", "2031-01-02T01:10:22-01:60",
		"2031-01-02T1:10:22Z", "2031-01-02T01:10:22,354Z", "2031-01-02T01:10:22.0123456789Z",
		"2031-02-29T01:10:22.02Z"} {
		if _, err := (Trigger{Type: "once", At: at}).Parse(); err == nil {
			t.Errorf("accepted %s", at)
		}
	}
	for _, at := range []string{"2031-01-02T01:10:22.001+05:45", "2031-01-02T00:00:00.123456789Z", "2031-11-02T01:30:00-05:00"} {
		s, err := (Trigger{Type: "once", At: at}).Parse()
		if err != nil || !s.at.Equal(instant(at)) {
			t.Error(at, err)
		}
	}
}

func TestAdvance(t *testing.T) {
	now := time.Now()
	s, _ := (Trigger{Type: "interval", Every: 60}).Parse()
	next, err := s.Advance(now.Add(-67*time.Minute-3*time.Second), now)
	if err != nil || next.Sub(now) != 57*time.Second {
		t.Error(next, err)
	}
}
func TestTemplates(t *testing.T) {
	s := Spec{Name: "sample", Params: map[string]string{"a": "A & B", "raw": "{{secret.K}}"}, Action: Action{Type: "http", Request: &Request{
		URL: "https://example.invalid/?q={{url:a}}", Body: `{"v":{{json:a}}}`, Headers: []Header{{Name: "Authorization", Value: "Bearer {{secret.K}}"}, {Name: "X-Variable", Value: "{{raw}}"}},
	}}}
	s.Defaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	a, err := s.Render(Variables{Secrets: func(name string) (string, bool) { return "value", name == "K" }})
	if err != nil {
		t.Fatal(err)
	}
	if a.Request.URL != "https://example.invalid/?q=A+%26+B" || a.Request.Body != `{"v":"A \u0026 B"}` || a.Request.Headers[0].Value != "Bearer value" || a.Request.Headers[1].Value != "{{secret.K}}" {
		t.Errorf("%+v", a.Request)
	}
	if s.Action.Request.Headers[0].Value != "Bearer {{secret.K}}" {
		t.Error("mutated original")
	}
	for _, v := range []map[string]string{{"bad": "x"}, {"raw": "abc\r\nX-New: abc"}} {
		if _, e := s.Render(Variables{Overrides: v, Secrets: func(string) (string, bool) { return "k", true }}); e == nil {
			t.Error(v)
		}
	}
}
func TestBadActions(t *testing.T) {
	for _, a := range []Action{
		{Type: "script", Program: &Program{Path: "/bin/sh", Script: "echo {{event_data}}"}},
		{Type: "command", Program: &Program{Path: "/bin/echo", Args: []string{"{{secret.X}}"}}},
		{Type: "command", Program: &Program{Path: "sh"}},
		{Type: "event", Event: &Event{Name: "ok", Data: "{{secret.NAME}}"}},
		{Type: "http", Request: &Request{URL: "https://example.invalid", Headers: []Header{{"Cookie", "abcd"}}}},
		{Type: "http", Request: &Request{URL: "https://example.invalid", Headers: []Header{{"Host", "other"}}}},
		{Type: "http", Request: &Request{URL: "https://user:x@example.invalid/"}},
		{Type: "http", Request: &Request{URL: "https://{{date}}.invalid/"}},
		{Type: "http", Request: &Request{URL: "https://example.invalid/{{typo}}"}},
		{Type: "http", Request: &Request{URL: "https://example.invalid", Expect: "200-100"}},
		{Type: "http", Request: &Request{URL: "https://example.invalid"}, Output: &Output{Type: "file", SaveAs: "../secret"}},
		{Type: "http", Request: &Request{URL: "https://example.invalid"}, Output: &Output{Type: "file", SaveAs: strings.Repeat("a", 241)}},
	} {
		s := Spec{Name: "test", Action: a}
		s.Defaults()
		if err := s.Validate(); err == nil {
			t.Errorf("accepted %+v", a)
		}
	}
}
