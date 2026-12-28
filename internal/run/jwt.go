package run

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"strings"
	"time"

	"autotask/internal/jsondata"
	"autotask/internal/plan"
)

var errJWT = errors.New("JWT 密钥长度、PEM 类型或曲线与算法不匹配。HS 系列请使用至少与摘要等长的随机密钥")

type jwtIssuer func(time.Time) (string, error)
type jwsSigner func([]byte) ([]byte, error)

func privateKey(raw string) (any, error) {
	block, rest := pem.Decode([]byte(raw))
	if block == nil || len(strings.TrimSpace(string(rest))) > 0 || len(block.Headers) > 0 {
		return nil, errJWT
	}
	switch block.Type {
	case "PRIVATE KEY":
		return x509.ParsePKCS8PrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	default:
		return nil, errJWT
	}
}
func makeJWS(alg, key string) (jwsSigner, error) {
	var hash crypto.Hash
	var curve elliptic.Curve
	switch {
	case strings.HasSuffix(alg, "256"):
		hash = crypto.SHA256
		curve = elliptic.P256()
	case strings.HasSuffix(alg, "384"):
		hash = crypto.SHA384
		curve = elliptic.P384()
	case strings.HasSuffix(alg, "512"):
		hash = crypto.SHA512
		curve = elliptic.P521()
	case alg == "EdDSA":
	default:
		return nil, errJWT
	}
	if strings.HasPrefix(alg, "HS") {
		if len(key) < hash.Size() || strings.Contains(key, "-----BEGIN ") {
			return nil, errJWT
		}
		return func(input []byte) ([]byte, error) {
			m := hmac.New(hash.New, []byte(key))
			m.Write(input)
			return m.Sum(nil), nil
		}, nil
	}
	pk, e := privateKey(key)
	if e != nil {
		return nil, errJWT
	}
	digest := func(input []byte) []byte { h := hash.New(); h.Write(input); return h.Sum(nil) }
	switch k := pk.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() < 2048 || k.N.BitLen() > 8192 || k.Validate() != nil {
			return nil, errJWT
		}
		if strings.HasPrefix(alg, "RS") {
			return func(input []byte) ([]byte, error) { return rsa.SignPKCS1v15(rand.Reader, k, hash, digest(input)) }, nil
		}
		if strings.HasPrefix(alg, "PS") {
			return func(input []byte) ([]byte, error) {
				return rsa.SignPSS(rand.Reader, k, hash, digest(input), &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hash})
			}, nil
		}
	case *ecdsa.PrivateKey:
		if strings.HasPrefix(alg, "ES") && k.Curve == curve {
			size := (curve.Params().BitSize + 7) / 8
			return func(input []byte) ([]byte, error) {
				r, s, e := ecdsa.Sign(rand.Reader, k, digest(input))
				if e != nil {
					return nil, errSigning
				}
				raw := make([]byte, 2*size)
				r.FillBytes(raw[:size])
				s.FillBytes(raw[size:])
				return raw, nil
			}, nil
		}
	case ed25519.PrivateKey:
		if alg == "EdDSA" {
			return func(input []byte) ([]byte, error) { return ed25519.Sign(k, input), nil }, nil
		}
	}
	return nil, errJWT
}
func newJWT(cfg plan.JWT, key string) (jwtIssuer, error) {
	header := map[string]string{"typ": "JWT", "alg": cfg.Algorithm}
	if cfg.KeyID != "" {
		header["kid"] = cfg.KeyID
	}
	claims := map[string]any{}
	if cfg.Claims != "" {
		raw, e := jsondata.Decode([]byte(cfg.Claims))
		var ok bool
		if claims, ok = raw.(map[string]any); e != nil || !ok {
			return nil, errors.New("JWT 声明格式错误或存在重复键")
		}
	}
	if cfg.TTL < 1 || cfg.TTL > 86400 {
		return nil, errJWT
	}
	sign, e := makeJWS(cfg.Algorithm, key)
	if e != nil {
		return nil, errJWT
	}
	encode := base64.RawURLEncoding.EncodeToString
	h, _ := json.Marshal(header)
	head := encode(h) + "."
	return func(now time.Time) (string, error) {
		body := maps.Clone(claims)
		body["iat"] = now.Unix()
		body["exp"] = now.Unix() + int64(cfg.TTL)
		if cfg.Unique {
			body["jti"] = rand.Text()
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return "", errSigning
		}
		input := head + encode(payload)
		sig, err := sign([]byte(input))
		if err != nil {
			return "", errSigning
		}
		return input + "." + encode(sig), nil
	}, nil
}
