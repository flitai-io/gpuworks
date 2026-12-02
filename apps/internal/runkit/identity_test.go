package runkit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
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
	raw, err := os.ReadFile("../../../internal/server/appentry/testdata/identity_golden.json")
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

// signForTest signs id as the platform does.
func signForTest(id Identity, secret string) string {
	raw, _ := json.Marshal(id)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func TestRequireIdentity(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("in")) })
	later := time.Now().Add(time.Minute).Unix()
	user := signForTest(Identity{UserID: 1, Username: "u", Role: "admin", Instance: "x", Expires: later}, goldenSecret)
	app := signForTest(Identity{Subject: SubjectApp, App: "a", From: "b", Instance: "x", Expires: later}, goldenSecret)
	robot := signForTest(Identity{Subject: "robot", Instance: "x", Expires: later}, goldenSecret)
	guarded := RequireIdentity(inner, goldenSecret, "/healthz")
	for _, tc := range []struct {
		name, method, path, header string
		status                     int
	}{
		{"an account", "GET", "/api/runs", user, 200},
		{"an app", "POST", "/api/runs", app, 200},
		{"no identity", "GET", "/api/runs", "", 401},
		{"an unknown subject", "GET", "/api/runs", robot, 401},
		{"a forged identity", "GET", "/api/runs", signForTest(Identity{Subject: SubjectApp, Expires: later}, "other"), 401},
		{"the health probe", "GET", "/healthz", "", 200},
		{"a write to the health path", "POST", "/healthz", "", 401},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.header != "" {
			req.Header.Set(IdentityHeader, tc.header)
		}
		guarded.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	// Off the platform nothing is checked.
	rec := httptest.NewRecorder()
	RequireIdentity(inner, "", "/healthz").ServeHTTP(rec, httptest.NewRequest("GET", "/api/runs", nil))
	if rec.Code != 200 {
		t.Fatalf("off the platform: %d", rec.Code)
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
