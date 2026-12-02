// Package runkit is what any Go app under apps/ can use to trust the
// platform: the verifier of the identity header the platform's web entry
// signs, and the golden vectors (testdata/identity_golden.json) that the
// platform's signer and the apps in other languages test against.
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

// Identity is who a request is for, the instance name, and when the header
// was issued and expires (unix seconds). Who is a subject: Subject "" is a
// signed-in account (its ID, username and role, admin or user); Subject
// SubjectApp is another app instance calling through the platform (its app
// and instance name in App and From), with no account. Keys this verifier
// does not know are ignored; the payload only grows.
type Identity struct {
	UserID   uint   `json:"uid,omitempty"`
	Username string `json:"usr,omitempty"`
	Role     string `json:"role,omitempty"`
	Instance string `json:"ins"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
	Subject  string `json:"sub,omitempty"`
	App      string `json:"app,omitempty"`
	From     string `json:"ins_from,omitempty"`
}

// SubjectApp marks an identity whose caller is an app instance.
const SubjectApp = "app"

// IsApp reports whether another app instance is calling.
func (id Identity) IsApp() bool { return id.Subject == SubjectApp }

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
	// A subject this verifier does not know is no one it can trust.
	if id.Subject != "" && id.Subject != SubjectApp {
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

// RequireIdentity admits only requests the platform forwarded: each must
// carry a valid identity header (a signed-in account's, or another app's
// call), except GET and HEAD of the open paths (the platform's health
// probe, which comes without one). With secret "" (off the platform)
// there is no identity to check and every request passes.
func RequireIdentity(next http.Handler, secret string, open ...string) http.Handler {
	if secret == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			for _, p := range open {
				if r.URL.Path == p {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		if _, err := RequestIdentity(r, secret); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		next.ServeHTTP(w, r)
	})
}
