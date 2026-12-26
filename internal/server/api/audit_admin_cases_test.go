package api

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The cases of auditCases for what administrators do to tenants and to their
// accounts, and what they and the tests of refusals prepare.

// fixtureAudit is who prepares a test.
func fixtureAudit() store.Audit { return store.SystemAudit(store.AuditSourceSeed, fixtureAction) }

// prepared is body once err, of what the case needs, is nil.
func prepared(t *testing.T, body string, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// tenantAdministrator adds the administrator boss to u's tenant and signs the
// rig in as boss.
func tenantAdministrator(t *testing.T, rig *tokenRig, u *store.User) *store.User {
	t.Helper()
	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	boss := &store.User{TenantID: u.TenantID, Username: "boss", Role: auth.RoleAdmin, PasswordHash: hash}
	if err := rig.st.DB().Create(boss).Error; err != nil {
		t.Fatal(err)
	}
	rig.session, err = managementSessionTestToken(t, rig.st, rig.signer,
		auth.Claims{UserID: boss.ID, Username: boss.Username, Role: boss.Role, TenantID: uint(boss.TenantID)})
	if err != nil {
		t.Fatal(err)
	}
	return boss
}

// newAccount is the object of a case that creates the account bob, the next
// one after those there are.
func newAccount(t *testing.T, rig *tokenRig, u *store.User) auditCaseObject {
	t.Helper()
	var last uint
	if err := rig.st.DB().Table("users").Select("max(id)").Scan(&last).Error; err != nil {
		t.Fatal(err)
	}
	return auditCaseObject{kind: "user", id: fmt.Sprint(last + 1), name: "bob", tenant: u.TenantID}
}

// accountCases are the write to /api/v1/users of the account ann of another
// tenant, or below it for a path, by that tenant's administrator and by a
// platform administrator who names the tenant. body prepares the write and
// returns its body; the object is ann unless object says otherwise.
func accountCases(path string, body func(*testing.T, *tokenRig, *store.User) string, object ...func(*testing.T, *tokenRig, *store.User) auditCaseObject) []auditCase {
	by := func(name, query string, signIn bool) auditCase {
		return auditCase{storage: name, deps: withAccountServices, request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			u := signInAccount(t, rig.st, "second", "ann")
			if signIn {
				tenantAdministrator(t, rig, u)
			}
			text := ""
			if body != nil {
				text = body(t, rig, u)
			}
			if len(object) > 0 {
				return "/api/v1/users" + path + query, text, object[0](t, rig, u)
			}
			return fmt.Sprintf("/api/v1/users/%d%s%s", u.ID, path, query), text, userObject(u)
		}}
	}
	return []auditCase{by("by the tenant's administrator", "", true), by("by a platform administrator", "?tenant_id=2", false)}
}

// withTenants lets a rig create tenants without a limit.
func withTenants(d *Deps) {
	withAccountServices(d)
	d.Extensions.TenantCapacity = func() *store.TenantLimit { return nil }
}

// newTenantCase creates the tenant acme with its first administrator: one event
// in the default tenant's record, and one that begins the new tenant's.
var newTenantCase = auditCase{storage: "with its first administrator", deps: withTenants,
	request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
		return "/api/v1/tenants", `{"slug":"acme","name":"` + auditSentinel + `","admin":{"username":"boss","display_name":"` + auditSentinel + `","password":"` + auditSentinel + `-Aa1"}}`,
			auditCaseObject{kind: "tenant", id: "2", name: "acme"}
	},
	also: []auditCaseObject{{kind: "user", id: "2", name: "boss", tenant: 2}},
}

var newTenantAloneCase = auditCase{storage: "alone", deps: withTenants, request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
	return "/api/v1/tenants", `{"slug":"acme","name":"` + auditSentinel + `"}`, auditCaseObject{kind: "tenant", id: "2", name: "acme"}
}}

// tenantCases is the write to the tenant second, or below it for a path, once
// prepare, when set, has run.
func tenantCases(path, body string, prepare func(*store.Store) error) []auditCase {
	return []auditCase{{deps: withTenants, request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		signInAccount(t, rig.st, "second", "ann")
		if prepare != nil {
			prepared(t, "", prepare(rig.st))
		}
		return "/api/v1/tenants/2" + path, body, auditCaseObject{kind: "tenant", id: "2", name: "second"}
	}}}
}
