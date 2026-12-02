package appentry

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// IdentityHeader carries who a proxied request is for. The entry removes
// whatever the client sent under this name and sets its own.
const IdentityHeader = "X-GPUWorks-Identity"

// IdentityTTL is how long a signed identity is valid after it is issued:
// long enough for a request to reach the app, short enough that a header
// copied from a log is of no use.
const IdentityTTL = 60 * time.Second

// Identity is the payload of the identity header, as JSON with these short
// keys (docs/reference/app-format.md "Identity header"): who is asking, the
// instance name the request is for, and when it was issued and expires
// (unix seconds).
//
// Who is asking is a subject. Sub "" (the key absent) is an account: its
// numeric ID, username and role (admin or user). Sub "app" is another app
// instance calling through the platform: its app and instance name, and no
// account (uid, usr and role absent). The payload only grows: a key never
// changes its meaning, a verifier ignores keys it does not know, and a new
// kind of caller is a new sub. A verifier that predates sub therefore sees
// an app call either as invalid (one that requires the account keys) or as
// a request without an account or role, never as an administrator.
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

// IdentityKeys derive each instance's identity secret from the server's
// master secret: an instance can verify the headers meant for it and sign
// none meant for another.
type IdentityKeys struct{ root []byte }

// identityDomain separates the identity root from every other key the
// master secret derives.
const identityDomain = "gpuworks app identity v1"

// NewIdentityKeys derives the identity root from master (the server's
// master.key).
func NewIdentityKeys(master string) IdentityKeys {
	m := hmac.New(sha256.New, []byte(master))
	m.Write([]byte(identityDomain))
	return IdentityKeys{root: m.Sum(nil)}
}

// Secret is instance instanceID's identity secret, the value of its
// ${GPUWORKS_IDENTITY_SECRET}: HMAC-SHA256(root, "app-identity:" + ID) in
// lowercase hex. Apps use the string as given as the HMAC key.
func (k IdentityKeys) Secret(instanceID string) string {
	if len(k.root) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, k.root)
	m.Write([]byte("app-identity:" + instanceID))
	return hex.EncodeToString(m.Sum(nil))
}

// SignIdentity encodes id as base64url(JSON) "." base64url(HMAC-SHA256(
// secret, the first part)), both unpadded.
func SignIdentity(id Identity, secret string) string {
	raw, _ := json.Marshal(id)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(identityMAC(payload, secret))
}

func identityMAC(payload, secret string) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// Errors VerifyIdentity returns.
var (
	ErrIdentityInvalid = errors.New("identity header is malformed or its signature does not match")
	ErrIdentityExpired = errors.New("identity header has expired")
)

// VerifyIdentity checks a header value signed with secret and returns its
// identity while it is valid at now. It is what an app does; the platform
// only signs, and uses it in tests.
func VerifyIdentity(value, secret string, now time.Time) (Identity, error) {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok || secret == "" {
		return Identity{}, ErrIdentityInvalid
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, identityMAC(payload, secret)) {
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

// identityFor is the header value for user's request to an instance.
func (s *Service) identityFor(user User, instanceID, instanceName string) string {
	now := s.now()
	id := Identity{UserID: user.ID, Username: user.Username, Role: user.Role, Instance: instanceName,
		IssuedAt: now.Unix(), Expires: now.Add(IdentityTTL).Unix()}
	return SignIdentity(id, s.identity.Secret(instanceID))
}

// appIdentityFor is the header value for a call from instance fromName of
// app fromApp to an instance, signed with the target's secret.
func (s *Service) appIdentityFor(fromApp, fromName, instanceID, instanceName string) string {
	now := s.now()
	id := Identity{Subject: SubjectApp, App: fromApp, From: fromName, Instance: instanceName,
		IssuedAt: now.Unix(), Expires: now.Add(IdentityTTL).Unix()}
	return SignIdentity(id, s.identity.Secret(instanceID))
}

// OnBehalfOfHeader carries, on a request an app makes to the platform API,
// the X-GPUWorks-Identity value the app received from the account it is
// serving: the platform records that account as who asked.
const OnBehalfOfHeader = "X-GPUWorks-On-Behalf-Of"

// OnBehalfOfValidity is how long after it was issued an identity may be
// forwarded: longer than IdentityTTL, since an app may hold a user's request
// (a form, a queue of its own) a little before it acts on it.
const OnBehalfOfValidity = 10 * time.Minute

// ErrIdentityNotAccount: a forwarded identity names no account (an app's
// call, or no user ID).
var ErrIdentityNotAccount = errors.New("identity header names no account")

// VerifyForwarded checks an identity an app forwards on behalf of the
// account it serves: signed with secret (the app's own instance's), issued
// no more than OnBehalfOfValidity before now (and not in the future beyond
// a minute's clock skew), and naming an account. Its own exp is not
// checked: the identity was valid when the app received it.
func VerifyForwarded(value, secret string, now time.Time) (Identity, error) {
	id, err := VerifyIdentity(value, secret, time.Unix(0, 0))
	switch {
	case errors.Is(err, ErrIdentityExpired):
		return Identity{}, ErrIdentityInvalid
	case err != nil:
		return Identity{}, err
	}
	issued := time.Unix(id.IssuedAt, 0)
	if now.Sub(issued) > OnBehalfOfValidity || issued.Sub(now) > time.Minute {
		return Identity{}, ErrIdentityExpired
	}
	if id.Subject != "" || id.UserID == 0 {
		return Identity{}, ErrIdentityNotAccount
	}
	return id, nil
}
