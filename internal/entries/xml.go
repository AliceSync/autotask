package entries

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

type element struct {
	name, base string
	permalink  bool
}

func attr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if strings.EqualFold(a.Name.Local, name) {
			if name == "base" && a.Name.Space != "http://www.w3.org/XML/1998/namespace" {
				continue
			}
			return strings.TrimSpace(a.Value)
		}
	}
	return ""
}

// Only direct children of a recognized entry provide fields. Nested markup
// contributes text, never links, instructions or new entries.
func (c *collector) xml(raw []byte) error {
	d := xml.NewDecoder(bytes.NewReader(raw))
	var stack []element
	var root, id, permalink string
	var item Item
	var value strings.Builder
	var level int
	var channel bool
	for n := 0; ; n++ {
		if n > MaxTokens {
			return errSize
		}
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errFormat
		}
		depth := len(stack)
		switch tok := t.(type) {
		case xml.Directive:
			return errFormat
		case xml.ProcInst:
			// A stylesheet hint before the root is common in RSS. Ignore it
			// entirely, just like a comment. Do not resolve its target.
			if root == "" && tok.Target == "xml-stylesheet" {
				continue
			}
			if n != 0 || tok.Target != "xml" {
				return errFormat
			}
		case xml.StartElement:
			if depth >= MaxDepth || len(tok.Attr) > 128 {
				return errSize
			}
			name := strings.ToLower(tok.Name.Local)
			base := c.base
			if depth == 0 {
				if root != "" {
					return errFormat
				}
				root = name
				switch root {
				case "rss":
					c.Format = "RSS"
				case "rdf":
					c.Format = "RSS 1.0"
				case "feed":
					c.Format = "Atom"
				default:
					return errFormat
				}
			} else {
				base = stack[depth-1].base
			}
			if b := attr(tok, "base"); b != "" {
				base = resolve(base, b)
			}
			stack = append(stack, element{name, base, name == "guid" && !strings.EqualFold(attr(tok, "isPermaLink"), "false")})
			if depth == 1 && name == "channel" && root != "feed" {
				if channel {
					return errFormat
				}
				channel = true
			}
			entry := root == "rss" && depth == 2 && stack[1].name == "channel" && name == "item" ||
				root == "rdf" && depth == 1 && name == "item" ||
				root == "feed" && depth == 1 && name == "entry"
			switch {
			case entry:
				level = depth + 1
				permalink = ""
				id = attr(tok, "about")
				item = Item{}
			case level == 0:
				continue
			case depth == level:
				value.Reset()
				switch name {
				case "link":
					href := resolve(base, attr(tok, "href"))
					switch strings.ToLower(attr(tok, "rel")) {
					case "", "alternate":
						if item.URL == "" {
							item.URL = href
						}
					case "enclosure":
						if item.Attachment == "" {
							item.Attachment = href
						}
					}
				case "enclosure":
					if item.Attachment == "" {
						item.Attachment = resolve(base, attr(tok, "url"))
					}
				}
			case depth > level:
				value.WriteByte(' ')
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(tok)) > 0 {
				return errFormat
			}
			if level != 0 && depth > level {
				value.Write(tok)
			}
		case xml.EndElement:
			if depth == 0 {
				return errFormat
			}
			e := stack[depth-1]
			stack = stack[:depth-1]
			switch {
			case level == 0:
				continue
			case level == depth:
				if item.URL == "" {
					item.URL = permalink
				}
				if err := c.add(id, item); err != nil {
					return err
				}
				level = 0
			case depth == level+1:
				s := strings.TrimSpace(value.String())
				if s == "" {
					continue
				}
				switch e.name {
				case "id", "guid":
					id = s
					if e.permalink && (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) {
						permalink = resolve(e.base, s)
					}
				case "title":
					if item.Title == "" {
						item.Title = s
					}
				case "link":
					if item.URL == "" {
						item.URL = resolve(e.base, s)
					}
				case "description", "summary":
					item.Summary = s
				case "encoded", "content":
					if item.Summary == "" {
						item.Summary = s
					}
				case "pubdate", "date", "published":
					item.Published = s
				case "updated":
					if item.Published == "" {
						item.Published = s
					}
				}
			default:
				value.WriteByte(' ')
			}
		}
	}
	if root == "" || len(stack) != 0 || root != "feed" && !channel {
		return errFormat
	}
	return nil
}
