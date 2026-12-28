package entries

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"autotask/internal/plan"
)

var unescape = strings.NewReplacer("~1", "/", "~0", "~")

// Lookup interprets a validated JSON Pointer without converting IDs to floats.
func Lookup(v any, ptr string) (any, bool) {
	if ptr == "" {
		return v, true
	}
	if ptr[0] != '/' {
		return nil, false
	}
	for _, segment := range strings.Split(ptr[1:], "/") {
		key := unescape.Replace(segment)
		switch obj := v.(type) {
		case map[string]any:
			var found bool
			if v, found = obj[key]; !found {
				return nil, false
			}
		case []any:
			n, err := strconv.Atoi(key)
			if err != nil || n < 0 || n >= len(obj) || strconv.Itoa(n) != key {
				return nil, false
			}
			v = obj[n]
		default:
			return nil, false
		}
	}
	return v, true
}

func Scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case json.Number:
		return x.String(), true
	case bool:
		return strconv.FormatBool(x), true
	default:
		return "", false
	}
}

type decoder struct {
	*json.Decoder
	count int
}

func (d *decoder) token() (json.Token, error) {
	d.count++
	if d.count > MaxTokens {
		return nil, errSize
	}
	v, err := d.Token()
	if err != nil {
		return nil, errFormat
	}
	return v, nil
}

// Decode incrementally so deeply nested or duplicate-key documents are
// rejected before they can be treated as a successful empty poll.
func (d *decoder) read(depth int) (any, error) {
	t, err := d.token()
	if err != nil {
		return nil, err
	}
	if _, ok := t.(json.Delim); !ok {
		return t, nil
	}
	if depth >= MaxDepth {
		return nil, errSize
	}
	var out any
	switch t {
	case json.Delim('['):
		a := []any{}
		for d.More() {
			val, e := d.read(depth + 1)
			if e != nil {
				return nil, e
			}
			a = append(a, val)
		}
		out = a
	case json.Delim('{'):
		m := make(map[string]any)
		for d.More() {
			k, e := d.token()
			if e != nil {
				return nil, e
			}
			key, ok := k.(string)
			if !ok {
				return nil, errFormat
			}
			if _, exists := m[key]; exists {
				return nil, errFormat
			}
			val, e := d.read(depth + 1)
			if e != nil {
				return nil, e
			}
			m[key] = val
		}
		out = m
	default:
		return nil, errFormat
	}
	_, err = d.token() // Decoder.Token enforces matching delimiters.
	return out, err
}

func (c *collector) json(raw []byte, p plan.Processor) error {
	d := decoder{Decoder: json.NewDecoder(bytes.NewReader(raw))}
	d.UseNumber()
	root, err := d.read(0)
	if err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errFormat
	}
	standard := p.Type == "feed"
	if standard {
		version, _ := Lookup(root, "/version")
		if version != "https://jsonfeed.org/version/1" && version != "https://jsonfeed.org/version/1.1" {
			return errFormat
		}
		c.Format = "JSON Feed"
		p = plan.Processor{Items: "/items", ID: "/id", Title: "/title", URL: "/url", Published: "/date_published", Summary: "/summary"}
	} else {
		c.Format = "JSON 列表"
	}
	list, _ := Lookup(root, p.Items)
	rows, ok := list.([]any)
	if !ok {
		return errors.New("未找到订阅数组，请检查列表路径")
	}
	if len(rows) > MaxItems {
		return errSize
	}
	for _, row := range rows {
		field := func(paths ...string) string {
			for _, path := range paths {
				if path == "" {
					continue
				}
				v, _ := Lookup(row, path)
				if text, ok := Scalar(v); ok && strings.TrimSpace(text) != "" {
					return text
				}
			}
			return ""
		}
		id := field(p.ID)
		item := Item{Title: field(p.Title), URL: resolve(c.base, field(p.URL)), Summary: field(p.Summary), Published: field(p.Published)}
		if standard {
			if item.URL == "" {
				item.URL = resolve(c.base, field("/external_url"))
			}
			if item.Summary == "" {
				item.Summary = field("/content_text", "/content_html")
			}
			if item.Published == "" {
				item.Published = field("/date_modified")
			}
			item.Attachment = resolve(c.base, field("/attachments/0/url"))
		} else {
			item.Attachment = resolve(c.base, field(p.Attachment))
			if item.Title == "" {
				return errors.New("有条目缺少可读取的标题，请检查标题路径")
			}
			if p.ID != "" && id == "" {
				return errors.New("有条目缺少指定的唯一标识，请检查 ID 路径")
			}
		}
		if err := c.add(id, item); err != nil {
			return err
		}
	}
	return nil
}
