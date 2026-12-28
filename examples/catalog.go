// Package examples exposes only the reviewed, disabled task definitions
// packaged with the binary. Never scan an operator's directory for templates.
package examples

import (
	"embed"
	"fmt"
	"strings"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

// Explicit allowlist: unrelated files are never published by a local build.
//
//go:embed order.txt
//go:embed split-download.json feed.json json-list.json archive.json
//go:embed hmac-api.json bitwarden-go-backup.json oauth-client.json jwt.json
//go:embed proxy-doh.json aws-s3.json token-exchange.json client-cert.json
//go:embed daily.json report.json oauth-refresh.json basic.json
//go:embed digest.json cookie.json query-key.json hmac-webhook.json
//go:embed hmac-clock.json query-version.json download-version.json release-event.json
//go:embed json-post.json hourly-event.json publish.json subscribe.json
//go:embed disk.json event-input.json
//go:embed header-key.json
var public embed.FS

type Template struct {
	ID   string    `json:"id"`
	Type string    `json:"type"`
	Task plan.Spec `json:"task"`
}

func Catalog() ([]Template, error) {
	order, err := public.ReadFile("order.txt")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Template
	for _, id := range strings.Fields(string(order)) {
		if seen[id] {
			return nil, fmt.Errorf("duplicate example %s", id)
		}
		seen[id] = true
		raw, err := public.ReadFile(id + ".json")
		if err != nil {
			return nil, err
		}
		var d plan.Definition
		if err := jsondata.UnmarshalObject(raw, &d); err != nil || d.Format != plan.DefinitionFormat || d.Task.Enabled {
			return nil, fmt.Errorf("invalid example %s", id)
		}
		d.Task.Defaults()
		if err := d.Task.Validate(); err != nil {
			return nil, fmt.Errorf("example %s: %w", id, err)
		}
		out = append(out, Template{ID: id, Type: d.Task.Action.DisplayType(), Task: d.Task})
	}
	return out, nil
}
