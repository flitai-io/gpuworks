package appentry

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

// The golden vector of the identity header, shared with
// apps/internal/runkit's verifier (and documented for apps in any
// language): the same secret, identity and header on both sides.
const (
	goldenSecret = "6b1d4c9e0a7f3d2b8c5e1f4a9d7b3c6e2f8a1d5c9b4e7f0a3d6c2b8e5f1a4d7c"
	goldenHeader = "eyJ1aWQiOjcsInVzciI6ImFsaWNlIiwicm9sZSI6ImFkbWluIiwiaW5zIjoibm90ZXMiLCJpYXQiOjE3OTYxMjY0MDAsImV4cCI6MTc5NjEyNjQ2MH0.9K4BAaXcG96E0F5TKy4RuDD_hmvZGMqgJ9Lf7FuWpGU"
)

var goldenIdentity = Identity{UserID: 7, Username: "alice", Role: "admin", Instance: "notes", IssuedAt: 1796126400, Expires: 1796126460}

// The app-call vector, shared with the verifiers as well
// (apps/internal/runkit/testdata/identity_golden.json "app_call").
const goldenAppHeader = "eyJpbnMiOiJub3RlcyIsImlhdCI6MTc5NjEyNjQwMCwiZXhwIjoxNzk2MTI2NDYwLCJzdWIiOiJhcHAiLCJhcHAiOiJmbG93cyIsImluc19mcm9tIjoicGlwZWxpbmUifQ.yVCRV57KRKjqX-pDEuVV4whmKDI3WVe1m9ed_r9HVBg"

func TestIdentityGoldenVectorOfAnAppCall(t *testing.T) {
	id := Identity{Subject: SubjectApp, App: "flows", From: "pipeline", Instance: "notes", IssuedAt: 1796126400, Expires: 1796126460}
	if got := SignIdentity(id, goldenSecret); got != goldenAppHeader {
		t.Fatalf("signed = %s", got)
	}
	got, err := VerifyIdentity(goldenAppHeader, goldenSecret, time.Unix(id.IssuedAt, 0))
	if err != nil || got != id {
		t.Fatalf("verified = %+v, %v", got, err)
	}
}

func TestIdentityGoldenVector(t *testing.T) {
	if got := SignIdentity(goldenIdentity, goldenSecret); got != goldenHeader {
		t.Fatalf("signed = %s", got)
	}
	got, err := VerifyIdentity(goldenHeader, goldenSecret, time.Unix(goldenIdentity.IssuedAt, 0))
	if err != nil || got != goldenIdentity {
		t.Fatalf("verified = %+v, %v", got, err)
	}
}

// An instance's secret is derived from the master secret and its ID alone,
// so it survives a restart and differs per instance and per server.
func TestIdentitySecretDerivation(t *testing.T) {
	keys := NewIdentityKeys("master-1")
	a := keys.Secret("app-0123456789ab")
	if a != "02349c5b5e0d7a1d85d85ceba7720bcd6a5d2b216bf4b8f62161ed7f5abbd88c" {
		t.Fatalf("secret = %s", a)
	}
	if a != NewIdentityKeys("master-1").Secret("app-0123456789ab") {
		t.Fatal("derivation is not stable")
	}
	if a == keys.Secret("app-0123456789ac") || a == NewIdentityKeys("master-2").Secret("app-0123456789ab") {
		t.Fatal("secrets collide across instances or servers")
	}
	if (IdentityKeys{}).Secret("app-0123456789ab") != "" {
		t.Fatal("keys without a root gave a secret")
	}
}

func TestVerifyIdentityRefusesWhatItShould(t *testing.T) {
	now := time.Unix(goldenIdentity.IssuedAt, 0)
	payload, sig, _ := strings.Cut(goldenHeader, ".")
	edited := SignIdentity(Identity{UserID: 1, Username: "mallory", Role: "admin", Instance: "notes",
		IssuedAt: goldenIdentity.IssuedAt, Expires: goldenIdentity.Expires}, goldenSecret)
	editedPayload, _, _ := strings.Cut(edited, ".")
	for name, tc := range map[string]struct {
		value, secret string
		at            time.Time
		want          error
	}{
		"payload swapped": {editedPayload + "." + sig, goldenSecret, now, ErrIdentityInvalid},
		"signature cut":   {payload + "." + sig[:10], goldenSecret, now, ErrIdentityInvalid},
		"no signature":    {payload, goldenSecret, now, ErrIdentityInvalid},
		"not base64":      {"%%%." + sig, goldenSecret, now, ErrIdentityInvalid},
		"wrong secret":    {goldenHeader, strings.Repeat("0", 64), now, ErrIdentityInvalid},
		"no secret":       {goldenHeader, "", now, ErrIdentityInvalid},
		"at expiry":       {goldenHeader, goldenSecret, time.Unix(goldenIdentity.Expires, 0), ErrIdentityExpired},
		"long after":      {goldenHeader, goldenSecret, now.Add(time.Hour), ErrIdentityExpired},
		"signed non-JSON": {"bm90LWpzb24." + "x", goldenSecret, now, ErrIdentityInvalid},
	} {
		if _, err := VerifyIdentity(tc.value, tc.secret, tc.at); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	// A JSON payload that is not an identity, correctly signed, is refused.
	raw := "bm90LWpzb24"
	if _, err := VerifyIdentity(raw+"."+b64(identityMAC(raw, goldenSecret)), goldenSecret, now); !errors.Is(err, ErrIdentityInvalid) {
		t.Fatalf("signed garbage: %v", err)
	}
	// Just before expiry it is still valid.
	if _, err := VerifyIdentity(goldenHeader, goldenSecret, time.Unix(goldenIdentity.Expires-1, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestIdentityForCarriesTheUserAndTheInstance(t *testing.T) {
	h := newHarness(t, nil)
	value := h.svc.identityFor(testAdmin, testInst, testName)
	id, err := VerifyIdentity(value, NewIdentityKeys(testMaster).Secret(testInst), h.clock.now())
	want := Identity{UserID: 7, Username: "alice", Role: "admin", Instance: testName,
		IssuedAt: h.clock.now().Unix(), Expires: h.clock.now().Add(IdentityTTL).Unix()}
	if err != nil || id != want {
		t.Fatalf("identity %+v, %v", id, err)
	}
	// Another instance's secret does not verify it.
	if _, err := VerifyIdentity(value, NewIdentityKeys(testMaster).Secret("app-other0000000"), h.clock.now()); !errors.Is(err, ErrIdentityInvalid) {
		t.Fatalf("other instance: %v", err)
	}
}

// A forwarded identity is good for OnBehalfOfValidity after it was issued,
// past its own exp, and only an account's, signed with the right secret.
func TestVerifyForwarded(t *testing.T) {
	issued := time.Unix(1796126400, 0)
	id := Identity{UserID: 7, Username: "alice", Role: "admin", Instance: "notes", IssuedAt: issued.Unix(), Expires: issued.Add(IdentityTTL).Unix()}
	value := SignIdentity(id, goldenSecret)
	if got, err := VerifyForwarded(value, goldenSecret, issued.Add(9*time.Minute)); err != nil || got != id {
		t.Fatalf("within the window: %+v %v", got, err)
	}
	for name, tc := range map[string]struct {
		value string
		at    time.Time
		want  error
	}{
		"stale":     {value, issued.Add(OnBehalfOfValidity + time.Second), ErrIdentityExpired},
		"future":    {value, issued.Add(-2 * time.Minute), ErrIdentityExpired},
		"forged":    {SignIdentity(id, "another-secret"), issued, ErrIdentityInvalid},
		"app call":  {SignIdentity(Identity{Subject: SubjectApp, App: "x", From: "y", Instance: "notes", IssuedAt: issued.Unix(), Expires: issued.Add(IdentityTTL).Unix()}, goldenSecret), issued, ErrIdentityNotAccount},
		"malformed": {"not-a-header", issued, ErrIdentityInvalid},
	} {
		if _, err := VerifyForwarded(tc.value, goldenSecret, tc.at); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
