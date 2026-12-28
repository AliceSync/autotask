package jsondata

import (
	"strings"
	"testing"
)

func TestBoundedJSON(t *testing.T) {
	doc, err := Decode([]byte(`{"n":12345678901234567890,"a/b":{"~":[false,"",null]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"/n": "12345678901234567890", "/a~1b/~0/0": "false", "/a~1b/~0/1": ""} {
		v, found := Lookup(doc, k)
		s, ok := Scalar(v)
		if !found || !ok || s != want {
			t.Fatal(k, s)
		}
	}
	for _, k := range []string{"bad", "/missing", "/n/0", "/a~1b/~0/01", "/a~1b/~0/-1", "/a~1b/~0/3"} {
		if _, found := Lookup(doc, k); found {
			t.Fatal(k)
		}
	}
	for _, bad := range []string{"", `{"a":1,"\u0061":2}`, `[{"b":{},"b":null}]`, `true false`, `{]`, `{"a":`, string([]byte{0xff}), strings.Repeat("[", MaxDepth+1) + strings.Repeat("]", MaxDepth+1), "[" + strings.Repeat("0,", MaxTokens) + "0]", strings.Repeat(" ", MaxBytes+1)} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Fatal("accepted invalid input", len(bad))
		}
	}
}

func TestExactPublicFields(t *testing.T) {
	type rev struct {
		Number int `json:"revision"`
	}
	type item struct {
		URL   string `json:"url"`
		Value string `json:"-"`
	}
	type config struct {
		rev
		Endpoints []*item           `json:"channels"`
		Params    map[string]string `json:"params"`
	}
	var v config
	if err := UnmarshalObject([]byte(`{"revision":2,"channels":[{"url":"chosen"}],"params":{"k":"a","K":"b"}}`), &v); err != nil || v.Number != 2 || len(v.Params) != 2 || v.Endpoints[0].URL != "chosen" {
		t.Fatal(err, v)
	}
	for _, bad := range []string{
		`{"revision":0,"Revision":4}`, `{"channels":[{"url":"original","URL":"changed"}]}`,
		`{"channels":[{"Value":"private"}]}`, `{"channels":{}}`, `{"params":[]}`, `{} {}`, `null`, `{"unknown":null}`, `{"params":{"city":null}}`, `{"revision":null}`, `{"channels":[null]}`,
		`{"channels":[{"url":1}]}`, `{"channels":[[]]}`, `{"params":{"x":{"y":true}}}`,
	} {
		var dst config
		if UnmarshalObject([]byte(bad), &dst) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if UnmarshalObject([]byte("{}"), nil) == nil || UnmarshalObject([]byte("{}"), v) == nil {
		t.Error("invalid target")
	}
}
