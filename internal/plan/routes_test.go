package plan

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNetworkChoices(t *testing.T) {
	proxy := Proxy{Mode: "custom", URL: "https://gateway.invalid:4443", Bootstrap: "203.0.113.1", SecretRef: "{{secret.PXY}}"}
	dns := Resolver{Mode: "doh", URL: "https://resolver.invalid:8443/dns-query", Bootstrap: "2001:db8::7"}
	global := Network{proxy, dns}
	if err := global.Validate(false); err != nil {
		t.Fatal(err)
	}
	task := Network{Proxy: Proxy{Mode: "direct"}}.Resolve(global, nil)
	if task.DNS != dns || task.Proxy.URL != "" {
		t.Fatal(task)
	}
	if n := (Network{Proxy: Proxy{Mode: "global"}, DNS: Resolver{Mode: "system"}}).Resolve(global, &task); n.Proxy != proxy || n.DNS.URL != "" {
		t.Fatal(n)
	}
	if (Network{}).Resolve(global, &task) != task {
		t.Fatal("inherit")
	}
	key := "local:only-test"
	n, e := global.Bind(func(k string) (string, bool) { return key, k == "PXY" })
	raw, _ := json.Marshal(n)
	if e != nil || n.Proxy.Credential != key || strings.Contains(string(raw), key) {
		t.Fatal("credential", e)
	}
	for _, bad := range []string{"missing-user", ":bad", "a:", "name:bad\nline"} {
		if _, e := global.Bind(func(string) (string, bool) { return bad, true }); e == nil {
			t.Fatal("invalid proxy credentials")
		}
	}
	for _, endpoint := range []string{"socks://proxy.invalid", "http://user:password@proxy.invalid", "http://proxy.invalid:0", "http://proxy.invalid:70000", "https://p.invalid/a", "http://p.invalid?", "http://p.invalid/?x=1", "{{secret.P}}", "https://127.0.0.1/"} {
		v := global
		v.Proxy.URL = endpoint
		if v.Validate(false) == nil {
			t.Error(endpoint)
		}
	}
	for _, endpoint := range []string{"http://r.invalid", "https://u@r.invalid/", "https://r.invalid/dns?token=foo", "https://r.invalid/#bad", "https://r.invalid/{}", "https://r.invalid:99999/dns"} {
		v := global
		v.DNS.URL = endpoint
		if v.Validate(false) == nil {
			t.Error(endpoint)
		}
	}
	for _, invalid := range []Network{
		{Proxy: Proxy{Mode: "global"}}, {DNS: Resolver{Mode: "global"}}, {Proxy: Proxy{Mode: "direct", URL: proxy.URL}}, {DNS: Resolver{Mode: "system", Family: "ipv4"}}, {Proxy: Proxy{Mode: "custom", URL: proxy.URL, SecretRef: "password"}}, {DNS: Resolver{Mode: "doh", URL: dns.URL, Bootstrap: "invalid"}}, {DNS: Resolver{Mode: "doh", URL: dns.URL, Family: "xyz"}},
	} {
		if invalid.Validate(false) == nil {
			t.Fatal(invalid)
		}
	}
}
