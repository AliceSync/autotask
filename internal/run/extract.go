package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"autotask/internal/entries"
)

// Only a selected scalar crosses the event boundary. The JSON document and
// extracted value are never copied into the upstream record by this operation.
func extractJSON(body []byte, pointer string) (string, error) {
	if len(body) > 2<<20 {
		return "", errors.New("用于事件的 JSON 响应超过 2 MiB")
	}
	if !strings.HasPrefix(pointer, "/") {
		return "", errors.New("JSON Pointer 无效")
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if !utf8.Valid(body) || d.Decode(&value) != nil || d.Decode(new(any)) != io.EOF {
		return "", errors.New("未收到完整且有效的 JSON 响应")
	}
	value, ok := entries.Lookup(value, pointer)
	if !ok {
		return "", errors.New("JSON 响应中找不到指定的事件字段")
	}
	text, ok := entries.Scalar(value)
	if !ok {
		return "", errors.New("事件字段应为字符串、数字或布尔值")
	}
	if len(text) > 16384 || strings.ContainsRune(text, 0) {
		return "", errors.New("响应字段超过 16 KiB 或含空字节")
	}
	return text, nil
}
