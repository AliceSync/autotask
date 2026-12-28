package examples

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestBundledTemplates(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	files, err := public.ReadDir(".")
	if err != nil || len(files) != len(catalog)+1 {
		t.Fatal("public files and index differ", err)
	}
	seen := map[string]bool{}
	for _, row := range catalog {
		t.Run(row.ID, func(t *testing.T) {
			a := row.Task.Action
			if row.Task.Enabled || a.DisplayType() != row.Type || row.Task.Notes == "" {
				t.Fatal("invalid template metadata")
			}
			if a.Auth != nil {
				seen[a.Auth.Type] = true
			}
			var urls []string
			if a.Request != nil {
				urls = append(urls, a.Request.URL)
			}
			if a.Auth != nil && a.Auth.Exchange != nil {
				urls = append(urls, a.Auth.Exchange.URL)
			}
			if a.Network != nil && a.Network.DNS.URL != "" {
				urls = append(urls, a.Network.DNS.URL)
			}
			for _, raw := range urls {
				u, e := url.Parse(raw)
				if e != nil || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".invalid") || u.User != nil {
					t.Fatalf("non-example url %q", raw)
				}
			}
			if a.Network != nil && a.Network.Proxy.URL != "" && a.Network.Proxy.URL != "socks5://127.0.0.1:1080" {
				t.Error("unexpected proxy")
			}
			if a.Program != nil && !slices.Contains([]string{"/bin/sh", "/usr/bin/df"}, a.Program.Path) {
				t.Error("review program before inclusion")
			}
			if _, err := json.Marshal(row); err != nil {
				t.Error(err)
			}
		})
	}
	for _, m := range []string{"header", "hmac", "basic", "digest", "bearer", "cookie", "query", "oauth2", "exchange", "jwt", "aws4"} {
		if !seen[m] {
			t.Errorf("no example for %s", m)
		}
	}
}
