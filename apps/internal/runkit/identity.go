package runkit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// The identity the platform's web entry adds to every request it forwards
// to an app (docs/reference/app-format.md, "Identity header"). It depends
// on the standard library only, as any app's own verifier can.
const (
	// IdentityHeader carries the signed identity.
	IdentityHeader = "X-GPUWorks-Identity"
	// EnvIdentitySecret is the per-instance secret it is signed with; empty
	// outside the platform.
	EnvIdentitySecret = "GPUWORKS_IDENTITY_SECRET"
)

// Identity is who a request is for: the account's ID, username and role
// (admin or user), the instance name, and when the header was issued and
// expires (unix seconds).
type Identity struct {
	UserID   uint   `json:"uid"`
	Username string `json:"usr"`
	Role     string `json:"role"`
	Instance string `json:"ins"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// Errors VerifyIdentity returns.
var (
	// ErrNoIdentitySecret: the app runs without the platform's secret, so
	// it trusts no identity header.
	ErrNoIdentitySecret = errors.New("no identity secret: not running on the platform")
	ErrIdentityMissing  = errors.New("the request has no identity header")
	ErrIdentityInvalid  = errors.New("identity header is malformed or its signature does not match")
	ErrIdentityExpired  = errors.New("identity header has expired")
)

// VerifyIdentity checks a header value against secret at now: it is
// base64url(JSON) "." base64url(HMAC-SHA256(secret, first part)), both
// unpadded, the secret's string used as the key as given, and valid until
// its exp.
func VerifyIdentity(value, secret string, now time.Time) (Identity, error) {
	if secret == "" {
		return Identity{}, ErrNoIdentitySecret
	}
	if value == "" {
		return Identity{}, ErrIdentityMissing
	}
	payload, sig, ok := strings.Cut(value, ".")
	if !ok {
		return Identity{}, ErrIdentityInvalid
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	if err != nil || !hmac.Equal(got, m.Sum(nil)) {
		return Identity{}, ErrIdentityInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Identity{}, ErrIdentityInvalid
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil {
		return Identity{}, ErrIdentityInvalid
	}
	if now.Unix() >= id.Expires {
		return Identity{}, ErrIdentityExpired
	}
	return id, nil
}

// RequestIdentity verifies r's identity header with secret now.
func RequestIdentity(r *http.Request, secret string) (Identity, error) {
	return VerifyIdentity(r.Header.Get(IdentityHeader), secret, time.Now())
}
