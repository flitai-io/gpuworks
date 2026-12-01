package runkit

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The golden vector the platform's signer pins too
// (internal/server/appentry's TestIdentityGoldenVector): what the platform
// sends, this verifies.
const (
	goldenSecret = "6b1d4c9e0a7f3d2b8c5e1f4a9d7b3c6e2f8a1d5c9b4e7f0a3d6c2b8e5f1a4d7c"
	goldenHeader = "eyJ1aWQiOjcsInVzciI6ImFsaWNlIiwicm9sZSI6ImFkbWluIiwiaW5zIjoibm90ZXMiLCJpYXQiOjE3OTYxMjY0MDAsImV4cCI6MTc5NjEyNjQ2MH0.9K4BAaXcG96E0F5TKy4RuDD_hmvZGMqgJ9Lf7FuWpGU"
)

var goldenIdentity = Identity{UserID: 7, Username: "alice", Role: "admin", Instance: "notes", IssuedAt: 1796126400, Expires: 1796126460}

func TestVerifyIdentityGoldenVector(t *testing.T) {
	got, err := VerifyIdentity(goldenHeader, goldenSecret, time.Unix(goldenIdentity.IssuedAt, 0))
	if err != nil || got != goldenIdentity {
		t.Fatalf("verified = %+v, %v", got, err)
	}
}

func TestVerifyIdentityRefusals(t *testing.T) {
	now := time.Unix(goldenIdentity.IssuedAt, 0)
	payload, sig, _ := strings.Cut(goldenHeader, ".")
	for name, tc := range map[string]struct {
		value, secret string
		at            time.Time
		want          error
	}{
		"off the platform": {goldenHeader, "", now, ErrNoIdentitySecret},
		"no header":        {"", goldenSecret, now, ErrIdentityMissing},
		"no signature":     {payload, goldenSecret, now, ErrIdentityInvalid},
		"payload edited":   {strings.Replace(payload, "J1", "J2", 1) + "." + sig, goldenSecret, now, ErrIdentityInvalid},
		"signature edited": {payload + "." + strings.Repeat("A", len(sig)), goldenSecret, now, ErrIdentityInvalid},
		"wrong secret":     {goldenHeader, strings.Repeat("0", 64), now, ErrIdentityInvalid},
		"expired":          {goldenHeader, goldenSecret, time.Unix(goldenIdentity.Expires, 0), ErrIdentityExpired},
	} {
		if _, err := VerifyIdentity(tc.value, tc.secret, tc.at); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	// RequestIdentity reads the header and checks it now: the golden one
	// expired long ago.
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set(IdentityHeader, goldenHeader)
	if _, err := RequestIdentity(r, goldenSecret); !errors.Is(err, ErrIdentityExpired) {
		t.Fatalf("request identity: %v", err)
	}
}
