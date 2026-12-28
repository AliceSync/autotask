package run

import (
	"strings"
	"testing"
)

func TestSelectEventScalar(t *testing.T) {
	b := []byte(`{"data":{"~a/b":[false,12345678901234567890,"v4",null],"":"empty"}}`)
	for key, want := range map[string]string{"/data/~0a~1b/0": "false", "/data/~0a~1b/1": "12345678901234567890", "/data/~0a~1b/2": "v4", "/data/": "empty"} {
		got, e := extractJSON(b, key)
		if e != nil || got != want {
			t.Fatal(key, got, e)
		}
	}
	for _, path := range []string{"/data", "/data/~0a~1b/3", "/data/~0a~1b/01", "/data/~0a~1b/-1", "/absent"} {
		if _, e := extractJSON(b, path); e == nil {
			t.Fatal(path)
		}
	}
	for _, body := range []string{`{"data":true}{}`, `{"data":`, `{"data":"` + strings.Repeat("a", 17000) + `"}`, strings.Repeat(" ", 2<<20) + "{}"} {
		if _, e := extractJSON([]byte(body), "/data"); e == nil {
			t.Fatal("unsafe event body")
		}
	}
}
