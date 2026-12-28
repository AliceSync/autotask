package run

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"autotask/internal/plan"
)

// The signer is immutable for one attempt. A new MAC and header map are
// created for each wire request, including retries and range probes.
type signer struct {
	rule             plan.Signing
	parts            []plan.SignPart
	algorithm        func() hash.Hash
	key              []byte
	body, bodyDigest string
}

func newSigner(rule plan.Signing, secret, body string) (*signer, error) {
	parts, err := rule.Compile()
	if err != nil {
		return nil, err
	}
	s := &signer{rule: rule, parts: parts, body: body}
	switch rule.Algorithm {
	case "sha256":
		s.algorithm = sha256.New
	case "sha384":
		s.algorithm = sha512.New384
	case "sha512":
		s.algorithm = sha512.New
	}
	invalid := errors.New("签名密钥为空、过长或与所选编码不符")
	if secret == "" || len(secret) > 16384 {
		return nil, invalid
	}
	switch rule.KeyEncoding {
	case "text":
		s.key = []byte(secret)
	case "hex":
		s.key, err = hex.DecodeString(secret)
	case "base64":
		if strings.ContainsAny(secret, "\r\n") {
			return nil, invalid
		}
		s.key, err = base64.StdEncoding.Strict().DecodeString(secret)
	}
	if err != nil || len(s.key) == 0 {
		return nil, invalid
	}
	if strings.Contains(rule.Message, "{{body_sha256}}") {
		h := sha256.New()
		io.WriteString(h, body)
		s.bodyDigest = hex.EncodeToString(h.Sum(nil))
	}
	return s, nil
}

func formatTimestamp(t time.Time, format string) string {
	switch format {
	case "unix":
		return strconv.FormatInt(t.Unix(), 10)
	case "unix_ms":
		return strconv.FormatInt(t.UnixMilli(), 10)
	case "rfc3339":
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

func formatNonce(n [16]byte, format string) string {
	switch format {
	case "hex":
		return hex.EncodeToString(n[:])
	case "base64url":
		return base64.RawURLEncoding.EncodeToString(n[:])
	case "uuid":
		n[6] = (n[6] & 0x0f) | 0x40
		n[8] = (n[8] & 0x3f) | 0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", n[:4], n[4:6], n[6:8], n[8:10], n[10:])
	}
	return ""
}

func encodeMAC(data []byte, encoding string) string {
	switch encoding {
	case "hex-upper":
		return strings.ToUpper(hex.EncodeToString(data))
	case "base64":
		return base64.StdEncoding.EncodeToString(data)
	case "base64url":
		return base64.RawURLEncoding.EncodeToString(data)
	}
	return hex.EncodeToString(data)
}

// Sign the expanded request. Query order, percent escapes and empty query
// delimiters are not re-encoded, and substitutions are never parsed again.
func (s *signer) writeMessage(dst io.Writer, req *http.Request, stamp, nonce string) {
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	for _, p := range s.parts {
		text := p.Literal
		switch p.Token {
		case "timestamp":
			text = stamp
		case "nonce":
			text = nonce
		case "method":
			text = req.Method
		case "host":
			text = req.URL.Host
		case "path":
			text = path
		case "query":
			text = req.URL.RawQuery
		case "target":
			text = req.URL.RequestURI()
		case "body":
			text = s.body
		case "body_sha256":
			text = s.bodyDigest
		case "content_type":
			text = req.Header.Get("Content-Type")
		case "range":
			text = req.Header.Get("Range")
		}
		io.WriteString(dst, text)
	}
}

func (s *signer) apply(req *http.Request, at time.Time, random [16]byte) {
	rule := s.rule
	stamp := formatTimestamp(at, rule.TimestampFormat)
	nonce := formatNonce(random, rule.NonceFormat)
	mac := hmac.New(s.algorithm, s.key)
	s.writeMessage(mac, req, stamp, nonce)
	if rule.TimestampHeader != "" {
		req.Header.Set(rule.TimestampHeader, stamp)
	}
	if rule.NonceHeader != "" {
		req.Header.Set(rule.NonceHeader, nonce)
	}
	value := encodeMAC(mac.Sum(nil), rule.Encoding)
	if rule.SignatureValue != "" {
		value = strings.NewReplacer("{{signature}}", value, "{{timestamp}}", stamp, "{{nonce}}", nonce).Replace(rule.SignatureValue)
	}
	req.Header.Set(rule.SignatureHeader, value)
}

type signingTransport struct {
	base   http.RoundTripper
	signer *signer
	clock  requestClock
	host   string
}

func (tr signingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != tr.host || req.URL.User != nil || req.Host != "" && req.Host != tr.host {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, errRedirect
	}
	var random [16]byte
	if tr.signer.rule.NonceFormat != "" {
		rand.Read(random[:])
	}
	wire := req.Clone(req.Context())
	tr.signer.apply(wire, tr.clock.now(), random)
	resp, err := tr.base.RoundTrip(wire)
	// Probes pass resp.Request to the next part. Do not propagate generated
	// headers or otherwise retain them after the round trip.
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

func (tr signingTransport) CloseIdleConnections() {
	if c, ok := tr.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// A preview accepts only public rules. The endpoint does not accept a URL,
// a request body, an arbitrary message to sign or a key from the caller.
type SigningPreview struct {
	Method   string      `json:"method"`
	URL      string      `json:"url"`
	Body     string      `json:"body,omitempty"`
	Key      string      `json:"key"`
	Header   http.Header `json:"headers"`
	Message  string      `json:"message"`
	ClockURL string      `json:"clockURL,omitempty"`
}

func PreviewSigning(rule plan.Signing) (SigningPreview, error) {
	var v SigningPreview
	v.Method, v.URL, v.Body = "POST", "https://example.invalid/api/events?tag=A%2FB&n=2", `{"event":"demo","id":7}`
	if strings.Contains(rule.Message, "{{range}}") {
		v.Method, v.Body = "GET", ""
	}
	req, err := http.NewRequest(v.Method, v.URL, strings.NewReader(v.Body))
	if err != nil {
		return SigningPreview{}, err
	}
	if v.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.Contains(rule.Message, "{{range}}") {
		req.Header.Set("Range", "bytes=0-1023")
	}
	v.Key = "autotask-demo-key"
	if rule.KeyEncoding == "hex" {
		v.Key = hex.EncodeToString([]byte(v.Key))
	}
	if rule.KeyEncoding == "base64" {
		v.Key = base64.StdEncoding.EncodeToString([]byte(v.Key))
	}
	s, err := newSigner(rule, v.Key, v.Body)
	if err != nil {
		return SigningPreview{}, err
	}
	if rule.ClockPath != "" {
		if req.URL.EscapedPath() == rule.ClockPath || rule.ClockPath == "events" {
			req.URL.Path += "-sample"
			v.URL = req.URL.String()
		}
		v.ClockURL, err = rule.ClockURL(req.URL)
		if err != nil {
			return SigningPreview{}, err
		}
	}
	var n [16]byte
	for i := range n {
		n[i] = byte(i)
	}
	at := time.UnixMilli(1700000000123)
	s.apply(req, at, n)
	v.Header = req.Header
	var msg strings.Builder
	s.writeMessage(&msg, req, formatTimestamp(at, rule.TimestampFormat), formatNonce(n, rule.NonceFormat))
	v.Message = msg.String()
	return v, nil
}
