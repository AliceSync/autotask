package run

import (
	"crypto/md5" // Only for a peer explicitly configured for HTTP Digest MD5.
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"hash"
	"io"
	"net/http"
	"strings"

	"autotask/internal/plan"
)

// Parse one challenge per field line, including quoted commas and escapes.
// Reject duplicate attributes instead of choosing an ambiguous challenge.
func digestFields(raw string) (map[string]string, bool) {
	if len(raw) > 8192 || !plan.ValidHeaderValue(raw) {
		return nil, false
	}
	scheme, tail, ok := strings.Cut(strings.TrimSpace(raw), " ")
	if !ok || !strings.EqualFold(scheme, "Digest") {
		return nil, false
	}
	out := map[string]string{}
	for len(tail) > 0 && len(out) < 24 {
		attr, rest, ok := strings.Cut(strings.TrimSpace(tail), "=")
		key := strings.ToLower(strings.TrimSpace(attr))
		if !ok || key == "" || strings.ContainsAny(key, " \t,\\\"") {
			return nil, false
		}
		if _, exists := out[key]; exists {
			return nil, false
		}
		rest = strings.TrimLeft(rest, " \t")
		if strings.HasPrefix(rest, "\"") {
			var val strings.Builder
			end := -1
			for i := 1; i < len(rest); i++ {
				c := rest[i]
				if c == '"' {
					end = i
					break
				}
				if c == '\\' {
					i++
					if i >= len(rest) {
						return nil, false
					}
					c = rest[i]
				}
				val.WriteByte(c)
			}
			if end < 0 {
				return nil, false
			}
			out[key] = val.String()
			rest = strings.TrimLeft(rest[end+1:], " \t")
			if rest != "" && rest[0] != ',' {
				return nil, false
			}
			tail = strings.TrimPrefix(rest, ",")
		} else {
			text, next, _ := strings.Cut(rest, ",")
			text = strings.TrimSpace(text)
			if text == "" || strings.ContainsAny(text, " \t\\\"") {
				return nil, false
			}
			out[key] = text
			tail = next
		}
	}
	_, realm := out["realm"]
	return out, tail == "" && realm && out["nonce"] != ""
}
func digestQuote(value string) string {
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(value) + "\""
}
func digestHash(alg string, strong string) (func() hash.Hash, string) {
	switch strings.TrimSuffix(strings.ToUpper(alg), "-SESS") {
	case "SHA-256":
		if strong == "" || strong == "sha256" {
			return sha256.New, "SHA-256"
		}
	case "SHA-512-256":
		if strong == "" || strong == "sha512-256" {
			return sha512.New512_256, "SHA-512-256"
		}
	case "MD5", "":
		if strong == "md5" {
			return md5.New, "MD5"
		}
	}
	return nil, ""
}
func digestHeader(b plan.Auth, challenge map[string]string, req *http.Request, cnonce string) (string, error) {
	newHash, algorithm := digestHash(challenge["algorithm"], b.DigestAlgorithm)
	if newHash == nil || strings.EqualFold(challenge["userhash"], "true") {
		return "", errChallenge
	}
	user, password, e := account(b)
	if e != nil {
		return "", e
	}
	hashText := func(s string) string { h := newHash(); io.WriteString(h, s); return hex.EncodeToString(h.Sum(nil)) }
	realm, nonce, uri := challenge["realm"], challenge["nonce"], req.URL.RequestURI()
	a1 := hashText(user + ":" + realm + ":" + password)
	session := strings.HasSuffix(strings.ToUpper(challenge["algorithm"]), "-SESS")
	if session {
		algorithm += "-sess"
		a1 = hashText(a1 + ":" + nonce + ":" + cnonce)
	}
	a2 := req.Method + ":" + uri
	qop := ""
	if available, has := challenge["qop"]; has {
		for _, q := range strings.Split(strings.ToLower(available), ",") {
			switch strings.TrimSpace(q) {
			case "auth-int":
				qop = "auth-int"
			case "auth":
				if qop == "" {
					qop = "auth"
				}
			}
		}
		if qop == "" {
			return "", errChallenge
		}
	}
	if qop == "auth-int" {
		h := newHash()
		if req.Body != nil && req.Body != http.NoBody {
			if req.GetBody == nil {
				return "", errChallenge
			}
			body, e := req.GetBody()
			if e != nil {
				return "", errChallenge
			}
			_, e = io.Copy(h, body)
			body.Close()
			if e != nil {
				return "", errChallenge
			}
		}
		a2 += ":" + hex.EncodeToString(h.Sum(nil))
	}
	proof := a1 + ":" + nonce + ":"
	fields := []string{"username=" + digestQuote(user), "realm=" + digestQuote(realm), "nonce=" + digestQuote(nonce), "uri=" + digestQuote(uri), "algorithm=" + algorithm}
	if qop != "" {
		proof += "00000001:" + cnonce + ":" + qop + ":"
		fields = append(fields, "qop="+qop, "nc=00000001")
	}
	if qop != "" || session {
		fields = append(fields, "cnonce="+digestQuote(cnonce))
	}
	if val, ok := challenge["opaque"]; ok {
		fields = append(fields, "opaque="+digestQuote(val))
	}
	fields = append(fields, "response="+digestQuote(hashText(proof+hashText(a2))))
	return "Digest " + strings.Join(fields, ", "), nil
}

// An explicit Digest request has at most one retry, only in response to
// HTTP 401. The retry receives a fresh random cnonce and the identical body.
func digestRetry(base http.RoundTripper, original *http.Request, first *http.Response, b plan.Auth) (*http.Response, error) {
	first.Body.Close()
	var challenge map[string]string
	for _, raw := range first.Header.Values("WWW-Authenticate") {
		fields, ok := digestFields(raw)
		if !ok {
			continue
		}
		if h, _ := digestHash(fields["algorithm"], b.DigestAlgorithm); h != nil {
			challenge = fields
			break
		}
	}
	if challenge == nil {
		return nil, errChallenge
	}
	header, e := digestHeader(b, challenge, original, rand.Text())
	if e != nil {
		return nil, e
	}
	req := original.Clone(original.Context())
	if original.Body != nil && original.Body != http.NoBody {
		if original.GetBody == nil {
			return nil, errChallenge
		}
		req.Body, e = original.GetBody()
		if e != nil {
			return nil, errChallenge
		}
	}
	req.Header.Set("Authorization", header)
	return base.RoundTrip(req)
}
