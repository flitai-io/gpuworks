package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The cases of auditCases that sign in, and what they and the tests of refused
// sign-ins prepare.

// adminObject is the account the rig is signed in with.
var adminObject = auditCaseObject{kind: "user", id: "1", name: "admin"}

func userObject(u *store.User) auditCaseObject {
	return auditCaseObject{kind: "user", id: fmt.Sprint(u.ID), name: u.Username, tenant: u.TenantID}
}

// signInAccount adds an account with testPassword to the tenant slug names,
// which it makes, or to the default one for "".
func signInAccount(t *testing.T, st *store.Store, slug, username string) *store.User {
	t.Helper()
	tenant := store.DefaultTenantID
	if slug != "" {
		created, err := st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.NewTenant{Slug: slug, Name: slug}, func() *store.TenantLimit { return nil })
		if err != nil {
			t.Fatal(err)
		}
		tenant = created.Tenant.ID
	}
	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	u := &store.User{TenantID: tenant, Username: username, Role: "user", PasswordHash: hash}
	if err := st.DB().Create(u).Error; err != nil {
		t.Fatal(err)
	}
	return u
}

func signInBody(t *testing.T, fields map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// passwordCase signs in to the tenant of slug with a password alone.
func passwordCase(name, slug string) auditCase {
	return auditCase{storage: name, action: auth.AuditSignIn, signIn: &auditSignInCase{},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			u := signInAccount(t, rig.st, slug, "ann")
			return "/api/v1/auth/login", signInBody(t, map[string]string{"username": "ann", "password": testPassword, "tenant": slug}), userObject(u)
		}}
}

// storeRedeemer redeems the tickets of a store, as the server's own does.
type storeRedeemer struct {
	fakeRedeemer
	st *store.Store
}

func (r storeRedeemer) RedeemSignInTicket(ticket, source, handle string) (*store.User, error) {
	return r.st.RedeemSignInTicket(ticket, source, handle)
}

// signInBinding is the binding of the tests' browser; withIdentitySource's
// source is acme.
const (
	signInBinding = "b1"
	acmeCookie    = signInBindingCookie + "=acme." + signInBinding
)

// withIdentitySource offers a sign-in through acme.
func withIdentitySource(d *Deps) {
	gate, err := featuregate.New(nil, nil)
	if err != nil {
		panic(err)
	}
	d.Extensions = ExtensionDeps{Features: gate, Accounts: storeRedeemer{st: d.Store},
		Extensions: []Extension{fakeExtension{name: "fake", routes: []RouteSpec{
			{Method: http.MethodGet, Pattern: "/x/fake/start", Access: AccessPublic, Community: true, SignIn: true}}}},
		SignIns: []SignInOption{{Source: "acme", Label: "Acme", Start: "/x/fake/start", Module: "fake"}}}
}

// signInTicket is a ticket for u, linked to acme under a subject no event may
// hold, that the browser with acmeCookie can redeem.
func signInTicket(t *testing.T, rig *tokenRig, u *store.User) string {
	t.Helper()
	in := rig.st.InTenant(u.TenantID)
	link, err := in.LinkIdentity(store.SystemAudit(store.AuditSourceSeed, fixtureAction), u.ID, "acme", auditSentinel)
	if err != nil {
		t.Fatal(err)
	}
	handle := (&apiHandlers{d: rig.deps}).signInHandle("acme", signInBinding)
	ticket, err := in.IssueSignInTicket(u.ID, link.ID, "acme", handle, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}

// connectorCase signs in to the tenant of slug through an identity source.
func connectorCase(name, slug string) auditCase {
	return auditCase{storage: name, action: auth.AuditSignIn, deps: withIdentitySource,
		signIn: &auditSignInCase{cookie: acmeCookie, before: []string{"sign_in_tickets", "user_identities"},
			done: func(rec *httptest.ResponseRecorder) bool {
				return rec.Code == http.StatusFound && rec.Header().Get("Location") == "/"
			}},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			u := signInAccount(t, rig.st, slug, "ann")
			return "/api/v1/auth/complete?ticket=" + signInTicket(t, rig, u), "", userObject(u)
		}}
}
