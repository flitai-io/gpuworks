package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// TestTheManifestOffersTheAccountsPage verifies when GET /api/v1/console/manifest
// includes accounts_available: omitted on a single-admin community server with no
// IAM/tenancy extension, and set to true when multi-tenancy, external sign-in,
// action restrictions, or multiple accounts in the default tenant are active
// (and only when the viewer has users.read).
//
//	CGO_ENABLED=0 go test -tags tenantguard -run TestTheManifestOffersTheAccountsPage ./internal/server/api/
func TestTheManifestOffersTheAccountsPage(t *testing.T) {
	openRig := func(t *testing.T, ext ExtensionDeps, extraUser bool, secondTenant bool) (*store.Store, http.Handler, *http.Cookie, *http.Cookie, *http.Cookie) {
		t.Helper()
		st, err := store.Open(filepath.Join(t.TempDir(), "accounts-manifest.db"), bus.New())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "gpuworks-test-password-2026"); err != nil {
			t.Fatal(err)
		}
		signer, err := auth.NewTokenSigner("accounts-manifest-secret", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		router := Router(Deps{Store: st, Bus: st.Bus, AuthSigner: signer, Extensions: ext})
		adminUser, err := st.UserByID(1)
		if err != nil {
			t.Fatal(err)
		}
		adminCookie := sessionCookie(t, st, adminUser)
		var memberCookie, otherAdminCookie *http.Cookie
		if extraUser {
			memberCookie = sessionCookie(t, st, createAccount(t, st, store.DefaultTenantID, "member", "user"))
		}
		if secondTenant {
			sec, err := st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{
				Slug: "acme", Name: "Acme",
				Admin: &store.NewTenantAdmin{Username: "boss", Password: "second-boss-password-2026"},
			}, func() *store.TenantLimit { return nil })
			if err != nil {
				t.Fatal(err)
			}
			otherAdminCookie = sessionCookie(t, st, sec.Admin)
		}
		return st, router, adminCookie, memberCookie, otherAdminCookie
	}

	getManifest := func(t *testing.T, router http.Handler, c *http.Cookie) (string, dto.ConsoleManifest) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/console/manifest", nil)
		req.AddCookie(c)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/console/manifest = %d %s", rec.Code, rec.Body.String())
		}
		var out dto.ConsoleManifest
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode manifest: %v (%s)", err, rec.Body.String())
		}
		return rec.Body.String(), out
	}

	for _, tc := range []struct {
		name         string
		ext          ExtensionDeps
		extraUser    bool
		secondTenant bool
		wantAdmin    bool
	}{
		{
			name:      "community single admin without extensions hides accounts",
			ext:       ExtensionDeps{Restrictions: func() *auth.ActionRestrictions { return nil }},
			wantAdmin: false,
		},
		{
			name:      "multi-tenancy capacity enables accounts",
			ext:       ExtensionDeps{TenantCapacity: func() *store.TenantLimit { return nil }},
			wantAdmin: true,
		},
		{
			name:         "existing second tenant enables accounts",
			secondTenant: true,
			wantAdmin:    true,
		},
		{
			name: "static external sign-in enables accounts",
			ext: ExtensionDeps{
				Extensions: []Extension{&fakeExtension{name: "fake", routes: []RouteSpec{
					{Method: http.MethodGet, Pattern: "/x/fake/start", Access: AccessPublic, Community: true, SignIn: true},
				}}},
				SignIns:  []SignInOption{{Source: "acme", Label: "Acme", Start: "/x/fake/start", Module: "fake"}},
				Accounts: fakeRedeemer{},
			},
			wantAdmin: true,
		},
		{
			name:      "dynamic external sign-in hook enables accounts",
			ext:       ExtensionDeps{SignInsFunc: func() []SignInOption { return nil }, Accounts: fakeRedeemer{}},
			wantAdmin: true,
		},
		{
			name: "active action restrictions enable accounts",
			ext: ExtensionDeps{Restrictions: func() *auth.ActionRestrictions {
				return auth.NewActionRestrictions([]auth.RestrictionRow{{TenantID: 1, UserID: 2, Allow: []string{"deployments.read"}}})
			}},
			wantAdmin: true,
		},
		{
			name:      "second user in default tenant enables accounts",
			extraUser: true,
			wantAdmin: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, router, adminCookie, memberCookie, otherAdminCookie := openRig(t, tc.ext, tc.extraUser, tc.secondTenant)
			raw, out := getManifest(t, router, adminCookie)
			if out.AccountsAvailable != tc.wantAdmin || strings.Contains(raw, `"accounts_available"`) != tc.wantAdmin {
				t.Fatalf("admin manifest = %s (DTO AccountsAvailable=%v), want %v", raw, out.AccountsAvailable, tc.wantAdmin)
			}
			if memberCookie != nil {
				mRaw, mOut := getManifest(t, router, memberCookie)
				if mOut.AccountsAvailable || strings.Contains(mRaw, "accounts_available") {
					t.Fatalf("member manifest = %s, want no accounts_available", mRaw)
				}
			}
			if otherAdminCookie != nil {
				oRaw, oOut := getManifest(t, router, otherAdminCookie)
				if !oOut.AccountsAvailable || !strings.Contains(oRaw, `"accounts_available":true`) {
					t.Fatalf("other tenant admin manifest = %s, want accounts_available:true", oRaw)
				}
			}
		})
	}

	// Restrictions removing users.read suppress accounts_available even when
	// tenant_shown and iamExtensionActive are both true (tenant 2 admin).
	t.Run("restricted users.read omits accounts_available under tenant_shown", func(t *testing.T) {
		var bossID uint
		ext := ExtensionDeps{Restrictions: func() *auth.ActionRestrictions {
			if bossID == 0 {
				return nil
			}
			return auth.NewActionRestrictions([]auth.RestrictionRow{{TenantID: 2, UserID: bossID, Allow: []string{"deployments.read"}}})
		}}
		st, router, _, _, otherAdminCookie := openRig(t, ext, false, true)
		users, err := st.InTenant(2).ListUsers()
		if err != nil || len(users) != 1 {
			t.Fatalf("tenant 2 users = %v, %v", users, err)
		}
		bossID = users[0].ID
		raw, out := getManifest(t, router, otherAdminCookie)
		if !out.TenantShown || out.AccountsAvailable || strings.Contains(raw, "accounts_available") {
			t.Fatalf("restricted tenant admin manifest = %s (tenant_shown=%v accounts_available=%v)", raw, out.TenantShown, out.AccountsAvailable)
		}
	})

	// Accounts are never deleted: once a manifest observes a second account in
	// the default tenant, otherUserSeen is latched so subsequent requests do
	// not depend on re-reading the second row.
	t.Run("second account latches otherUserSeen", func(t *testing.T) {
		st, router, adminCookie, _, _ := openRig(t, ExtensionDeps{}, false, false)
		if raw, out := getManifest(t, router, adminCookie); out.AccountsAvailable || strings.Contains(raw, "accounts_available") {
			t.Fatalf("before second user, manifest = %s, want no accounts_available", raw)
		}
		bob := createAccount(t, st, store.DefaultTenantID, "bob", "user")
		if raw, out := getManifest(t, router, adminCookie); !out.AccountsAvailable {
			t.Fatalf("after second user, manifest = %s, want accounts_available:true", raw)
		}
		// Remove the test-only second row behind the store's back: a latched
		// otherUserSeen still returns true without re-querying.
		if err := st.DB().Exec("DELETE FROM users WHERE id = ?", bob.ID).Error; err != nil {
			t.Fatal(err)
		}
		if raw, out := getManifest(t, router, adminCookie); !out.AccountsAvailable {
			t.Fatalf("after latching, manifest = %s, want latched accounts_available:true", raw)
		}
	})

	// Nil store returns false even with an IAM extension; store read errors
	// fail closed (false), do not latch, and only log when ctx is not canceled.
	t.Run("nil store and read errors fail closed without latching", func(t *testing.T) {
		nilStore := &apiHandlers{d: Deps{Extensions: ExtensionDeps{Accounts: fakeRedeemer{}}}}
		if nilStore.accountsInUse(context.Background(), true) {
			t.Fatal("accountsInUse with nil store = true, want false")
		}

		st, err := store.Open(filepath.Join(t.TempDir(), "err.db"), bus.New())
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		ah := &apiHandlers{d: Deps{Store: st, Log: slog.New(slog.NewTextHandler(&logBuf, nil))}}
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if ah.accountsInUse(canceled, false) {
			t.Fatal("accountsInUse on closed store (canceled ctx) = true, want false")
		}
		if logBuf.Len() != 0 {
			t.Fatalf("canceled ctx logged warning: %s", logBuf.String())
		}
		if ah.accountsInUse(context.Background(), false) {
			t.Fatal("accountsInUse on closed store = true, want false")
		}
		if ah.otherUserSeen.Load() {
			t.Fatal("failed read must not latch otherUserSeen")
		}
		if !strings.Contains(logBuf.String(), "additional accounts") {
			t.Fatalf("active ctx store error did not log warning: %q", logBuf.String())
		}
	})
}
