package entries

import (
	"errors"
	"strings"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

func (c *collector) json(raw []byte, p plan.Processor) error {
	root, err := jsondata.Decode(raw)
	if err != nil {
		return err
	}
	standard := p.Type == "feed"
	if standard {
		version, _ := jsondata.Lookup(root, "/version")
		if version != "https://jsonfeed.org/version/1" && version != "https://jsonfeed.org/version/1.1" {
			return errFormat
		}
		c.Format = "JSON Feed"
		p = plan.Processor{Items: "/items", ID: "/id", Title: "/title", URL: "/url", Published: "/date_published", Summary: "/summary"}
	} else {
		c.Format = "JSON 列表"
	}
	list, _ := jsondata.Lookup(root, p.Items)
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
				v, _ := jsondata.Lookup(row, path)
				if text, ok := jsondata.Scalar(v); ok && strings.TrimSpace(text) != "" {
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
