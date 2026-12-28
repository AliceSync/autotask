//go:build !utls

package run

import (
	"errors"
	"net/http"
)

const HasUTLS = false

func (r Runner) browserTransport(string) (http.RoundTripper, error) {
	return nil, errors.New("此版本未编入 uTLS")
}
