package suiteweb

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
)

// sign makes an identity header the way the platform's entry signs one
// (docs/reference/app-format.md "Identity header").
func sign(payload []byte) string {
	p := base64.RawURLEncoding.EncodeToString(payload)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
