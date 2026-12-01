package appentry

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

// grant is what an entry cookie carries, signed. The generation makes every
// cookie of an instance invalid once the instance is rebuilt, restarted or
// deleted and recreated; the session and its user are who signed in (the
// session must still be that user's); the console origin is the only page
// allowed to frame the entry.
type grant struct {
	InstanceID    string `json:"i"`
	Generation    int64  `json:"g"`
	SessionHash   string `json:"s"`
	UserID        uint   `json:"u"`
	ConsoleOrigin string `json:"o"`
	Expires       int64  `json:"e"` // unix seconds
}

func cookieName(instanceID string) string { return cookieNamePrefix + instanceID }

// cookieDomain separates the cookie MAC from any other use of the key.
const cookieDomain = "gpuworks app entry cookie v1\x00"

func (s *Service) mac(payload string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(cookieDomain))
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// sign encodes g as base64url(JSON) "." base64url(HMAC).
func (s *Service) sign(g grant) string {
	raw, _ := json.Marshal(g)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(s.mac(payload))
}

// verify returns the grant of an untampered, unexpired cookie value.
func (s *Service) verify(value string, now time.Time) (grant, bool) {
	payload, sig, ok := strings.Cut(value, ".")
	if !ok {
		return grant{}, false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.mac(payload)) {
		return grant{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return grant{}, false
	}
	var g grant
	if err := json.Unmarshal(raw, &g); err != nil || now.Unix() >= g.Expires {
		return grant{}, false
	}
	return g, true
}
