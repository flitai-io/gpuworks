package extmodule

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ADR 0101 step 7 contract test (decisions 5 & 6, 2026-12-11 & 2026-12-12
// amendments):
//
//   - pushing a default_member fallback row restricts tenant members
//     (including accounts created after the push);
//
//   - it does NOT restrict tenant admins;
//
//   - an explicit per-user row from the same owner overrides that owner's
//     default_member row for that user;
//
//   - granting and revoking tenant admin takes effect on the next request
//     without re-pushing the table.
//
//     go test -tags tenantguard -run TestDefaultMemberActionRestrictionFallbackAndAdminExemption ./internal/testenv/extmodule/
func TestDefaultMemberActionRestrictionFallbackAndAdminExemption(t *testing.T) {
	gk := &gateModule{name: "gatekeeper", routes: true}
	sv := newGateSite(t, gk).boot()
	st := sv.a.Store()

	if err := st.DB().Create(&store.Tenant{ID: 2, Slug: "branch", Name: "Branch"}).Error; err != nil {
		t.Fatal(err)
	}
	createToken := func(username, role string) (uint, string) {
		t.Helper()
		hash, err := auth.HashPassword(memberPassword)
		if err != nil {
			t.Fatal(err)
		}
		u := store.User{TenantID: 2, Username: username, Role: role, PasswordHash: hash}
		if err := st.DB().Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		tok, _, err := st.InTenant(2).CreatePlatformToken(
			store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
			u.ID, username+"-tok", store.PlatformTokenWrite, nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID, tok
	}

	_, adminTok := createToken("carol", auth.RoleAdmin)
	daveID, daveTok := createToken("dave", "user")
	erinID, erinTok := createToken("erin", "user")

	// Push default_member fallback row for tenant 2 (deployments.read only)
	// plus an explicit per-user row for erin (deployments.read + deployments.create).
	push(t, gk, `{"rows":[`+
		`{"allow":["deployments.read"],"default_member":true,"tenant_id":2},`+
		`{"allow":["deployments.create","deployments.read"],"tenant_id":2,"user_id":`+jsonUint(erinID)+`}]}`)

	// 1. Existing member without an account row (dave) is bound by default_member.
	if got := sv.answer(t, daveTok, http.MethodGet, "/api/v1/deployments"); got != "200 -" {
		t.Fatalf("dave GET deployments = %s, want 200 -", got)
	}
	if got := sv.answer(t, daveTok, http.MethodPost, "/api/v1/deployments"); got != "403 ACTION_NOT_ALLOWED deployments.create" {
		t.Fatalf("dave POST deployments = %s, want 403 ACTION_NOT_ALLOWED deployments.create", got)
	}
	if got := sv.answer(t, daveTok, http.MethodGet, "/api/v1/apikeys"); got != "403 ACTION_NOT_ALLOWED apikeys.read" {
		t.Fatalf("dave GET apikeys = %s, want 403 ACTION_NOT_ALLOWED apikeys.read", got)
	}
	if acts := sv.actions(t, daveTok); !slices.Equal(acts, []string{"deployments.read"}) {
		t.Fatalf("dave console actions = %v, want [deployments.read]", acts)
	}

	// 2. Newly created member account after the push is immediately bound by default_member.
	_, frankTok := createToken("frank", "user")
	if got := sv.answer(t, frankTok, http.MethodGet, "/api/v1/deployments"); got != "200 -" {
		t.Fatalf("new member frank GET deployments = %s, want 200 -", got)
	}
	if got := sv.answer(t, frankTok, http.MethodPost, "/api/v1/deployments"); got != "403 ACTION_NOT_ALLOWED deployments.create" {
		t.Fatalf("new member frank POST deployments = %s, want 403 ACTION_NOT_ALLOWED deployments.create", got)
	}

	// 3. Tenant admin (carol) is NOT restricted by default_member.
	if got := sv.answer(t, adminTok, http.MethodGet, "/api/v1/apikeys"); got != "200 -" {
		t.Fatalf("tenant admin carol GET apikeys = %s, want 200 -", got)
	}
	if got := sv.answer(t, adminTok, http.MethodPost, "/api/v1/deployments"); strings.Contains(got, "ACTION_NOT_ALLOWED") {
		t.Fatalf("tenant admin carol POST deployments was blocked by default_member: %s", got)
	}

	// 4. Member with an explicit per-user row from the same owner (erin)
	// overrides default_member: allowed deployments.create, still refused apikeys.read.
	if got := sv.answer(t, erinTok, http.MethodPost, "/api/v1/deployments"); strings.Contains(got, "ACTION_NOT_ALLOWED") {
		t.Fatalf("erin POST deployments was blocked despite explicit account row: %s", got)
	}
	if got := sv.answer(t, erinTok, http.MethodGet, "/api/v1/apikeys"); got != "403 ACTION_NOT_ALLOWED apikeys.read" {
		t.Fatalf("erin GET apikeys = %s, want 403 ACTION_NOT_ALLOWED apikeys.read", got)
	}

	// 5. Granting tenant admin to dave immediately exempts him from default_member
	// without re-pushing the table; revoking tenant admin immediately re-binds him.
	if got := sv.answer(t, sv.admin, http.MethodPost, "/api/v1/users/"+jsonUint(daveID)+"/grant-admin?tenant_id=2"); got != "200 -" {
		t.Fatalf("grant-admin dave = %s, want 200 -", got)
	}
	if got := sv.answer(t, daveTok, http.MethodGet, "/api/v1/apikeys"); got != "200 -" {
		t.Fatalf("promoted dave GET apikeys = %s, want 200 -", got)
	}
	if got := sv.answer(t, daveTok, http.MethodPost, "/api/v1/deployments"); strings.Contains(got, "ACTION_NOT_ALLOWED") {
		t.Fatalf("promoted dave POST deployments = %s, want allowed past restrictions", got)
	}
	if got := sv.answer(t, sv.admin, http.MethodPost, "/api/v1/users/"+jsonUint(daveID)+"/revoke-admin?tenant_id=2"); got != "200 -" {
		t.Fatalf("revoke-admin dave = %s, want 200 -", got)
	}
	if got := sv.answer(t, daveTok, http.MethodGet, "/api/v1/apikeys"); got != "403 ACTION_NOT_ALLOWED apikeys.read" {
		t.Fatalf("demoted dave GET apikeys = %s, want 403 ACTION_NOT_ALLOWED apikeys.read", got)
	}
	if got := sv.answer(t, daveTok, http.MethodPost, "/api/v1/deployments"); got != "403 ACTION_NOT_ALLOWED deployments.create" {
		t.Fatalf("demoted dave POST deployments = %s, want 403 ACTION_NOT_ALLOWED deployments.create", got)
	}
}
