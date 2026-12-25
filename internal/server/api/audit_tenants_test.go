package api

import (
	"fmt"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// Giving a tenant the name or the state it has leaves no event, and none is
// missed.
func TestTenantAdministrationThatChangesNothing(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st, withTenants)
	signInAccount(t, st, "second", "ann")
	var want []auditlog.Event
	for _, w := range []struct{ method, change, body, name string }{
		{http.MethodPatch, "", `{"name":"second"}`, ""},
		{http.MethodPatch, "", `{"name":"Second"}`, auth.AuditTenantRename},
		{http.MethodPatch, "", `{"name":" Second "}`, ""},
		{http.MethodPost, "/enable", "", ""},
		{http.MethodPost, "/disable", `{"reason":"policy"}`, auth.AuditTenantDisable},
		{http.MethodPost, "/disable", `{"reason":"security"}`, ""}, // the first reason stays
		{http.MethodPost, "/enable", "", auth.AuditTenantEnable},
		{http.MethodPost, "/enable", "", ""},
	} {
		if rec := rig.do(rig.session, w.method, "/api/v1/tenants/2"+w.change, w.body); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", w.change, w.body, rec.Code, rec.Body)
		}
		if w.name != "" {
			want = append(want, auditlog.Event{TenantID: 1, Action: w.name, ObjectKind: "tenant", ObjectID: "2", ObjectName: "second", Result: auditlog.ResultOK})
		}
	}
	got := recorded(t, st, memory)
	for i, e := range got {
		got[i] = auditlog.Event{TenantID: e.TenantID, Action: e.Action, ObjectKind: e.ObjectKind, ObjectID: e.ObjectID, ObjectName: e.ObjectName, Result: e.Result}
	}
	wantEvents(t, got, want)
}

// A refused change of a tenant names the tenant that was asked for, in the
// record of whoever asked, and no ok stands beside it.
func TestRefusedTenantAdministrationIsRecorded(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st, withTenants)
	ann := signInAccount(t, st, "second", "ann")
	platform := rig.session
	tenantAdministrator(t, rig, ann)
	var want []auditlog.Event
	for _, c := range []struct{ bearer, method, path, body, action, id, code string }{
		{rig.session, http.MethodPost, "/2/disable", `{"reason":"admin"}`, auth.AuditTenantDisable, "2", ErrorActionNotAllowed},
		{rig.session, http.MethodPost, "", `{"slug":"acme","name":"Acme"}`, auth.AuditTenantCreate, "", ErrorActionNotAllowed},
		{platform, http.MethodPost, "/1/disable", `{"reason":"admin"}`, auth.AuditTenantDisable, "1", ErrorTenantDefaultProtected},
		{platform, http.MethodPost, "/99/enable", "", auth.AuditTenantEnable, "99", ErrorTenantNotFound},
		{platform, http.MethodPatch, "/2", `{"name":" "}`, auth.AuditTenantRename, "2", ErrorTenantNameInvalid},
		{platform, http.MethodPost, "", `{"slug":"second","name":"` + auditSentinel + `"}`, auth.AuditTenantCreate, "", ErrorTenantSlugTaken},
		{platform, http.MethodPost, "", `{"slug":"acme","name":"Acme","admin":{"username":" "}}`, auth.AuditTenantCreate, "", ErrorUsernameInvalid},
	} {
		if rec := rig.do(c.bearer, c.method, "/api/v1/tenants"+c.path, c.body); answerCode(t, rec) != c.code {
			t.Fatalf("%s %s = %d %s, want %s", c.path, c.body, rec.Code, rec.Body, c.code)
		}
		claims, err := rig.signer.Verify(c.bearer)
		if err != nil {
			t.Fatal(err)
		}
		e := auditlog.Event{TenantID: 1, ActorKind: store.AuditActorSession, ActorUserID: claims.UserID, ActorName: claims.Username, Action: c.action,
			Result: auditlog.ResultRefused, Code: c.code, ClientAddr: "192.0.2.1", CredentialRef: auth.SessionRef(claims.SessionID)}
		if c.bearer != platform {
			e.TenantID = 2
		}
		if c.id != "" {
			e.ObjectKind, e.ObjectID = "tenant", c.id
		}
		want = append(want, e)
	}
	if n, err := st.CountTenants(t.Context()); err != nil || n != 2 {
		t.Errorf("%d tenants, %v, want the two there were", n, err)
	}
	wantEvents(t, recorded(t, st, memory), want)
}

// No column of an event of a tenant's administration holds its display name,
// or the password or display name of its first administrator.
func TestTenantAdministrationEventsHoldNoSecret(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := newTokenRigOn(t, st, withTenants)
	const password, name, renamed, display = "first-Password-of-boss-1", "name-41c7", "renamed-41c7", "display-41c7"
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "", fmt.Sprintf(`{"slug":"acme","name":%q,"admin":{"username":"boss","display_name":%q,"password":%q}}`, name, display, password), http.StatusCreated},
		{http.MethodPost, "", fmt.Sprintf(`{"slug":"acme","name":%q,"admin":{"username":"boss","password":%q}}`, name, password), http.StatusConflict},
		{http.MethodPatch, "/2", fmt.Sprintf(`{"name":%q}`, renamed), http.StatusOK},
	} {
		if rec := rig.do(rig.session, c.method, "/api/v1/tenants"+c.path, c.body); rec.Code != c.status {
			t.Fatalf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	boss, err := st.InTenant(2).UserByID(2)
	if err != nil {
		t.Fatal(err)
	}
	noSecretInEvents(t, st, 4, []string{password, name, renamed, display, boss.PasswordHash})
}
