package runkit

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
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

// The app-call vector: another instance calling, no account.
const goldenAppHeader = "eyJpbnMiOiJub3RlcyIsImlhdCI6MTc5NjEyNjQwMCwiZXhwIjoxNzk2MTI2NDYwLCJzdWIiOiJhcHAiLCJhcHAiOiJmbG93cyIsImluc19mcm9tIjoicGlwZWxpbmUifQ.yVCRV57KRKjqX-pDEuVV4whmKDI3WVe1m9ed_r9HVBg"

var goldenAppIdentity = Identity{Instance: "notes", IssuedAt: 1796126400, Expires: 1796126460, Subject: SubjectApp, App: "flows", From: "pipeline"}

func TestVerifyIdentityAppCallVector(t *testing.T) {
	got, err := VerifyIdentity(goldenAppHeader, goldenSecret, time.Unix(goldenAppIdentity.IssuedAt, 0))
	if err != nil || got != goldenAppIdentity || !got.IsApp() || got.Role == "admin" {
		t.Fatalf("verified = %+v, %v", got, err)
	}
	if goldenIdentity.IsApp() {
		t.Fatal("an account's identity reads as an app")
	}
}

func TestVerifyIdentityGoldenVector(t *testing.T) {
	got, err := VerifyIdentity(goldenHeader, goldenSecret, time.Unix(goldenIdentity.IssuedAt, 0))
	if err != nil || got != goldenIdentity {
		t.Fatalf("verified = %+v, %v", got, err)
	}
}

// Apps written in other languages (apps/evalscope's Python verifier) test
// against testdata/identity_golden.json; it must hold this same vector.
func TestGoldenVectorFileMatches(t *testing.T) {
	raw, err := os.ReadFile("testdata/identity_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Secret   string   `json:"secret"`
		Identity Identity `json:"identity"`
		Header   string   `json:"header"`
		AppCall  struct {
			Identity Identity `json:"identity"`
			Header   string   `json:"header"`
		} `json:"app_call"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file.Secret != goldenSecret || file.Header != goldenHeader || file.Identity != goldenIdentity ||
		file.AppCall.Header != goldenAppHeader || file.AppCall.Identity != goldenAppIdentity {
		t.Fatalf("testdata/identity_golden.json = %+v, want the vectors in this file", file)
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
