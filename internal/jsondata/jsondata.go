// Package jsondata reads bounded JSON documents without rounding numbers or
// accepting ambiguous keys. It is shared by plans, HTTP clients and imports.
package jsondata

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MaxBytes  = 2 << 20
	MaxDepth  = 48
	MaxTokens = 120000
)

var errFormat = errors.New("JSON 文档格式错误、字段重复或包含多余内容")
var errSize = errors.New("JSON 文档过深或过于复杂")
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
// rejected before the document can be used.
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

// Decode rejects trailing documents, invalid UTF-8 and repeated keys.
func Decode(raw []byte) (any, error) {
	if len(raw) > MaxBytes || !utf8.Valid(raw) {
		return nil, errFormat
	}
	d := decoder{Decoder: json.NewDecoder(bytes.NewReader(raw))}
	d.UseNumber()
	root, err := d.read(0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errFormat
	}
	return root, nil
}
