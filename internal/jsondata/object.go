package jsondata

import (
	"encoding/json"
	"reflect"
	"strings"
)

// UnmarshalObject accepts the exact public JSON names of a tagged config
// struct. encoding/json alone also accepts case-insensitive matches, so
// "url" and "URL" in one file could silently target the same field.
// Operator-defined keys such as parameter names remain case sensitive.
func UnmarshalObject(raw []byte, dst any) error {
	root, err := Decode(raw)
	if err != nil {
		return err
	}
	t := reflect.TypeOf(dst)
	if _, ok := root.(map[string]any); !ok || t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct {
		return errFormat
	}
	if !make(fieldTable).accept(root, t.Elem()) {
		return errFormat
	}
	return json.Unmarshal(raw, dst)
}

type fieldTable map[reflect.Type]map[string]reflect.Type

func (known fieldTable) accept(value any, t reflect.Type) bool {
	// Configuration fields are optional by omission. In particular, null
	// must not silently become a zero revision, empty override or no guard.
	if value == nil {
		return false
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch doc := value.(type) {
	case map[string]any:
		if t.Kind() == reflect.Map {
			for _, v := range doc {
				if !known.accept(v, t.Elem()) {
					return false
				}
			}
			return true
		}
		if t.Kind() != reflect.Struct {
			return false
		}
		fields := known[t]
		if fields == nil {
			fields = make(map[string]reflect.Type)
			for _, f := range reflect.VisibleFields(t) {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if f.IsExported() && name != "" && name != "-" {
					fields[name] = f.Type
				}
			}
			known[t] = fields
		}
		for k, v := range doc {
			if child, ok := fields[k]; !ok || !known.accept(v, child) {
				return false
			}
		}
	case []any:
		if t.Kind() != reflect.Slice && t.Kind() != reflect.Array {
			return false
		}
		for _, v := range doc {
			if !known.accept(v, t.Elem()) {
				return false
			}
		}
	}
	return true
}
