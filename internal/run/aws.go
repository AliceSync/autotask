package run

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"autotask/internal/plan"
)

func awsEscape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
func awsQuery(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	params := strings.Split(raw, "&")
	for i, p := range params {
		k, v, _ := strings.Cut(p, "=")
		key, e := url.QueryUnescape(k)
		if e != nil {
			return "", errSigning
		}
		val, e := url.QueryUnescape(v)
		if e != nil {
			return "", errSigning
		}
		if strings.EqualFold(key, "X-Amz-Signature") || strings.EqualFold(key, "X-Amz-Credential") {
			return "", errSigning
		}
		params[i] = awsEscape(key) + "=" + awsEscape(val)
	}
	// Compare encoded names first. Sorting complete name=value pairs puts a0
	// before a because "0" sorts before "=", which is not SigV4 order.
	slices.SortFunc(params, func(left, right string) int {
		lk, lv, _ := strings.Cut(left, "=")
		rk, rv, _ := strings.Cut(right, "=")
		if cmp := strings.Compare(lk, rk); cmp != 0 {
			return cmp
		}
		return strings.Compare(lv, rv)
	})
	return strings.Join(params, "&"), nil
}
func awsPath(u *url.URL, service string) string {
	p := u.EscapedPath()
	if p == "" {
		return "/"
	}
	// S3 object keys preserve repeated slashes and existing escapes.
	if service == "s3" {
		return p
	}
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	parts := strings.Split(clean, "/")
	for i, s := range parts {
		parts[i] = awsEscape(s)
	}
	return strings.Join(parts, "/")
}
func shaHex(s string) string {
	d := sha256.Sum256([]byte(s))
	return hex.EncodeToString(d[:])
}
func awsMAC(key []byte, text string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(text))
	return m.Sum(nil)
}

// Header-based SigV4 with a complete payload digest, including empty bodies.
// Range headers are in place by the time a particular request is signed.
func signAWS(req *http.Request, body string, b plan.Auth, at time.Time) error {
	a := b.AWS
	if a == nil || a.Access == "" || strings.IndexFunc(a.Access, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) >= 0 {
		return errAuthInput
	}
	query, e := awsQuery(req.URL.RawQuery)
	if e != nil {
		return e
	}
	date := at.UTC().Format("20060102T150405Z")
	day := date[:8]
	digest := shaHex(body)
	req.Header.Set("X-Amz-Date", date)
	req.Header.Set("X-Amz-Content-Sha256", digest)
	if a.Session != "" {
		req.Header.Set("X-Amz-Security-Token", a.Session)
	}
	host := req.URL.Host
	if req.URL.Port() == "443" {
		host = strings.TrimSuffix(host, ":443")
	}
	values := map[string]string{"host": host}
	names := []string{"host"}
	for h, vv := range req.Header {
		name := strings.ToLower(h)
		if name != "content-type" && name != "range" && name != "if-range" && !strings.HasPrefix(name, "x-amz-") {
			continue
		}
		clean := make([]string, len(vv))
		for i, v := range vv {
			clean[i] = strings.Join(strings.Fields(v), " ")
		}
		values[name] = strings.Join(clean, ",")
		names = append(names, name)
	}
	slices.Sort(names)
	signed := strings.Join(names, ";")
	var fields strings.Builder
	for _, name := range names {
		fields.WriteString(name + ":" + values[name] + "\n")
	}
	canonical := strings.Join([]string{req.Method, awsPath(req.URL, a.Service), query, fields.String(), signed, digest}, "\n")
	scope := day + "/" + a.Region + "/" + a.Service + "/aws4_request"
	input := "AWS4-HMAC-SHA256\n" + date + "\n" + scope + "\n" + shaHex(canonical)
	key := []byte("AWS4" + b.Value)
	for _, part := range []string{day, a.Region, a.Service, "aws4_request"} {
		key = awsMAC(key, part)
	}
	sig := hex.EncodeToString(awsMAC(key, input))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+a.Access+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
	return nil
}
