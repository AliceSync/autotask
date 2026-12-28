// Package plan defines the persisted task format and its validation rules.
package plan

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

type Trigger struct {
	Type  string `json:"type"`
	At    string `json:"at,omitempty"`
	Every int    `json:"every,omitempty"`
	Clock string `json:"clock,omitempty"`
	Days  []int  `json:"days,omitempty"`
	Cron  string `json:"cron,omitempty"`
	Zone  string `json:"zone,omitempty"`
	Event string `json:"event,omitempty"`
}

type field struct {
	mask uint64
	star bool
}

func (f field) has(v int) bool { return f.mask&(uint64(1)<<v) != 0 }

type Schedule struct {
	kind                              string
	at                                time.Time
	every                             time.Duration
	zone                              *time.Location
	minute, hour, day, month, weekday field
}

// time.Parse also accepts single-digit hours, comma fractions and offsets
// such as +24:00 and +00:60. Guard the wire shape before persisting a time:
// such offsets can silently change the instant or fail JSON marshaling.
var onceLayout = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

func (t Trigger) Parse() (Schedule, error) {
	s := Schedule{kind: t.Type, zone: time.Local}
	if len(t.Zone) > 128 || len(t.Cron) > 256 || len(t.Clock) > 16 || len(t.Event) > 256 || len(t.At) > 48 || len(t.Days) > 7 {
		return s, errors.New("计划字段超出长度限制")
	}
	if t.Zone != "" && t.Zone != "Local" {
		z, err := time.LoadLocation(t.Zone)
		if err != nil {
			return s, errors.New("时区无效，请填写 IANA 时区名，例如 Asia/Shanghai")
		}
		s.zone = z
	}
	expr := t.Cron
	switch t.Type {
	case "manual":
		return s, nil
	case "event":
		if !ValidEvent(t.Event) {
			return s, errors.New("请填写有效的事件名")
		}
		return s, nil
	case "once":
		v, err := time.Parse(time.RFC3339, t.At)
		if err != nil || !onceLayout.MatchString(t.At) || v.Year() < 1970 || v.Year() > 9998 {
			return s, errors.New("一次性时间需要带时区，格式为 RFC 3339")
		}
		s.at = v
		return s, nil
	case "interval":
		if t.Every < 1 || t.Every > 31536000 {
			return s, errors.New("间隔须在 1 秒至 365 天之间")
		}
		s.every = time.Duration(t.Every) * time.Second
		return s, nil
	case "daily", "weekly":
		tm, err := time.Parse("15:04", t.Clock)
		if err != nil || len(t.Clock) != 5 {
			return s, errors.New("请选择有效时间，格式为 HH:MM")
		}
		days := "*"
		if t.Type == "weekly" {
			if len(t.Days) == 0 || len(t.Days) > 7 {
				return s, errors.New("请至少选择一周中的一天")
			}
			selected := make([]string, len(t.Days))
			for i, d := range t.Days {
				if d < 0 || d > 6 {
					return s, errors.New("星期应为 0 到 6")
				}
				selected[i] = strconv.Itoa(d)
			}
			days = strings.Join(selected, ",")
		}
		expr = fmt.Sprintf("%d %d * * %s", tm.Minute(), tm.Hour(), days)
	case "cron":
	default:
		return s, errors.New("不支持的触发方式")
	}
	parts := strings.Fields(expr)
	if len(parts) != 5 || len(expr) > 256 {
		return s, errors.New("Cron 需要五个字段，依次为分、时、日、月、星期")
	}
	for i, def := range []struct {
		out    *field
		lo, hi int
		name   string
	}{
		{&s.minute, 0, 59, "分"}, {&s.hour, 0, 23, "时"}, {&s.day, 1, 31, "日"}, {&s.month, 1, 12, "月"}, {&s.weekday, 0, 7, "星期"},
	} {
		f, err := parseField(parts[i], def.lo, def.hi)
		if err != nil {
			return s, fmt.Errorf("Cron 的%s字段无效（%d–%d）", def.name, def.lo, def.hi)
		}
		*def.out = f
	}
	if s.weekday.has(7) {
		s.weekday.mask |= 1
	}
	return s, nil
}

func parseField(raw string, lo, hi int) (field, error) {
	var f field
	invalid := errors.New("invalid field")
	num := func(v string) (int, error) {
		if v == "" || strings.Trim(v, "0123456789") != "" {
			return 0, invalid
		}
		return strconv.Atoi(v)
	}
	for _, part := range strings.Split(raw, ",") {
		span, inc, stepped := strings.Cut(part, "/")
		step := 1
		var err error
		if stepped {
			step, err = num(inc)
			if err != nil || step < 1 || step > hi-lo+1 {
				return f, invalid
			}
		}
		a, b := lo, hi
		if span == "*" {
			if step == 1 {
				f.star = true
			}
		} else {
			start, end, hasEnd := strings.Cut(span, "-")
			a, err = num(start)
			if err != nil {
				return f, invalid
			}
			if hasEnd {
				b, err = num(end)
				if err != nil {
					return f, invalid
				}
			} else if !stepped {
				b = a
			}
		}
		if a < lo || b > hi || a > b {
			return f, invalid
		}
		for j := a; j <= b; j += step {
			f.mask |= uint64(1) << j
		}
	}
	return f, nil
}

// Next returns a strictly later instant. Calendar schedules use real instants
// so that non-existent minutes are skipped and repeated minutes both occur.
func (s Schedule) Next(after time.Time) (time.Time, error) {
	switch s.kind {
	case "manual", "event":
		return time.Time{}, nil
	case "once":
		if !s.at.After(after) {
			return time.Time{}, errors.New("一次性任务的执行时间需要晚于当前时间")
		}
		return s.at, nil
	case "interval":
		return after.Add(s.every), nil
	}
	v := after.In(s.zone).Truncate(time.Minute).Add(time.Minute)
	end := v.AddDate(9, 0, 0) // covers the leap-year gap around a non-leap century
	for v.Before(end) {
		year, month, day := v.Date()
		dom, dow := s.day.has(day), s.weekday.has(int(v.Weekday()))
		ok := dom && dow
		if !s.day.star && !s.weekday.star {
			ok = dom || dow
		}
		if !s.month.has(int(month)) || !ok {
			// A midnight transition may normalize to the previous day.
			next := time.Date(year, month, day+1, 0, 0, 0, 0, s.zone)
			if !next.After(v) {
				next = v.Add(time.Minute)
			}
			v = next
			continue
		}
		h, m, _ := v.Clock()
		if s.hour.has(h) && s.minute.has(m) {
			return v, nil
		}
		// Never jump over an offset transition, even in half-hour DST zones.
		jump := v.Add(time.Duration(60-m) * time.Minute)
		if s.hour.has(h) {
			jump = v.Add(time.Minute)
		}
		if _, transition := v.ZoneBounds(); !transition.IsZero() && transition.Before(jump) {
			jump = transition
		}
		v = jump
	}
	return time.Time{}, errors.New("计划没有可用的执行日期，请检查月份和日期")
}

// Advance coalesces missed ticks while preserving the interval anchor.
func (s Schedule) Advance(due, now time.Time) (time.Time, error) {
	if s.kind == "interval" {
		if due.After(now) {
			return due, nil
		}
		return now.Add(s.every - now.Sub(due)%s.every), nil
	}
	if s.kind == "once" {
		return time.Time{}, nil
	}
	return s.Next(now)
}

func (t Trigger) Preview(now time.Time, n int) ([]time.Time, error) {
	s, err := t.Parse()
	if err != nil {
		return nil, err
	}
	times := []time.Time{}
	for i := 0; i < n; i++ {
		now, err = s.Next(now)
		if err != nil {
			return nil, err
		}
		if now.IsZero() {
			break
		}
		times = append(times, now)
		if t.Type == "once" {
			break
		}
	}
	return times, nil
}
