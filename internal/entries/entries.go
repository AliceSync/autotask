// Package entries normalizes untrusted documents. It has no HTTP client,
// scripting engine, filesystem access or external entity resolver.
package entries

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

const (
	MaxBytes  = jsondata.MaxBytes
	MaxItems  = 500
	MaxDepth  = jsondata.MaxDepth
	MaxTokens = jsondata.MaxTokens
)

var (
	errSize   = errors.New("订阅内容超限，最多 2 MiB、500 条记录，或结构过于复杂")
	errFormat = errors.New("未能识别有效的 RSS、Atom 或 JSON Feed，请检查来源或选择 JSON 列表")
	tags      = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
)

type Item struct {
	Key        string `json:"-"`
	Title      string `json:"title"`
	URL        string `json:"url,omitempty"`
	Attachment string `json:"attachment,omitempty"`
	Published  string `json:"published,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type Batch struct {
	Format     string `json:"format"`
	Total      int    `json:"total"`
	Matched    int    `json:"matched"`
	Duplicates int    `json:"duplicates"`
	Items      []Item `json:"items"`
}

type collector struct {
	Batch
	base             string
	include, exclude []string
	seen             map[string]bool
}

func Parse(raw []byte, base string, p plan.Processor, o plan.Output) (Batch, error) {
	if len(raw) > MaxBytes {
		return Batch{}, errSize
	}
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if len(raw) == 0 || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return Batch{}, errFormat
	}
	if _, err := plan.CheckURL(base); err != nil {
		return Batch{}, err
	}
	if o.FirstLimit == 0 {
		o.FirstLimit = 20
	}
	a := plan.Action{Type: "http", Request: &plan.Request{URL: base, Method: "GET", Expect: "200"}, Processor: &p, Output: &o}
	if err := a.ValidateCollection(); err != nil {
		return Batch{}, err
	}
	c := collector{base: base, include: keywords(o.Include), exclude: keywords(o.Exclude), seen: make(map[string]bool)}
	c.Items = []Item{}
	var err error
	if p.Type == "json-list" || raw[0] == '{' {
		err = c.json(raw, p)
	} else {
		err = c.xml(raw)
	}
	if err != nil {
		return Batch{}, err
	}
	return c.Batch, nil
}
func keywords(raw string) []string {
	var out []string
	for line := range strings.Lines(raw) {
		if s := strings.TrimSpace(strings.ToLower(line)); s != "" {
			out = append(out, s)
		}
	}
	return out
}
func matches(text string, words []string) bool {
	for _, s := range words {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

func plain(s string, limit int) string {
	// Presentation only. The UI also escapes every value as plain text.
	s = tags.ReplaceAllString(html.UnescapeString(s), " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= limit {
		return s
	}
	i := limit - 3
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "…"
}

func resolve(base, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\\\r\n\t") {
		return ""
	}
	parent, e := url.Parse(base)
	if e != nil {
		return ""
	}
	ref, e := url.Parse(raw)
	if e != nil {
		return ""
	}
	u := parent.ResolveReference(ref)
	u.Fragment = ""
	u.RawFragment = ""
	res := u.String()
	if _, err := plan.CheckURL(res); err != nil || len(res) > 1536 || u.Opaque != "" {
		return ""
	}
	return res
}

func (c *collector) add(id string, item Item) error {
	c.Total++
	if c.Total > MaxItems {
		return errSize
	}
	item.Title = plain(item.Title, 320)
	item.Summary = plain(item.Summary, 800)
	item.Published = plain(item.Published, 96)
	if item.Title == "" {
		item.Title = plain(item.Summary, 160)
	}
	if item.Title == "" {
		item.Title = plain(item.URL, 160)
	}
	if item.Title == "" {
		item.Title = plain(item.Attachment, 160)
	}
	if item.Title == "" {
		return errors.New("无法从订阅条目读取标题、摘要或链接")
	}
	text := strings.ToLower(item.Title + "\n" + item.Summary)
	if len(c.include) > 0 && !matches(text, c.include) || matches(text, c.exclude) {
		return nil
	}
	id = strings.TrimSpace(id)
	switch {
	case id != "":
		id = "id:" + id
	case item.URL != "":
		id = "url:" + item.URL
	case item.Attachment != "":
		id = "file:" + item.Attachment
	default:
		id = "text:" + item.Title + "\x00" + item.Published + "\x00" + item.Summary
	}
	sum := sha256.Sum256([]byte(id))
	item.Key = base64.RawURLEncoding.EncodeToString(sum[:16])
	if c.seen[item.Key] {
		c.Duplicates++
		return nil
	}
	c.seen[item.Key] = true
	c.Matched++
	c.Items = append(c.Items, item)
	return nil
}
