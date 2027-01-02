package api

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The cases of auditCases for second factors and for what people do to their
// own account, and what they and the tests of refusals prepare.

// storeNotices marks notices in the store, as the server's own does.
type storeNotices struct{ st *store.Store }

func (storeNotices) Refresh() {}

func (storeNotices) List(store.TenantID, uint) (dto.NoticeList, error) { return dto.NoticeList{}, nil }

func (n storeNotices) MarkRead(a store.Audit, tenant store.TenantID, userID uint, ids []string) error {
	return n.st.InTenant(tenant).MarkNoticesRead(a, userID, ids, time.Now())
}

// withAccountServices lets the store seal second factors and the server mark
// notices.
func withAccountServices(d *Deps) {
	box, err := auth.NewSecretbox("audit-account-test-master")
	if err != nil {
		panic(err)
	}
	d.Store.SetSecretbox(box)
	d.Notices = storeNotices{d.Store}
}

// ownCase is a write of the administrator to its own account.
func ownCase(request func(*testing.T, *tokenRig) (path, body string)) auditCase {
	return auditCase{deps: withAccountServices, request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		path, body := request(t, rig)
		return path, body, adminObject
	}}
}

// enrollmentCase stores nothing, so its event follows it.
var enrollmentCase = func() auditCase {
	c := ownCase(func(*testing.T, *tokenRig) (string, string) { return "/api/v1/auth/mfa/totp/enrollment", "" })
	c.afterEffect = true
	return c
}()

func startTOTP(t *testing.T, st *store.Store, tenant store.TenantID, id uint, at time.Time) *store.TOTPEnrollment {
	t.Helper()
	e, err := st.InTenant(tenant).BeginTOTPEnrollment(id, at)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func codeAt(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := mfa.TOTPCode(secret, mfa.TOTPStep(at))
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func codeNow(t *testing.T, secret string) string { return codeAt(t, secret, time.Now()) }

// enrollTOTP gives the account id a second factor, a while ago so that the
// code of now is not used yet, and returns its secret.
func enrollTOTP(t *testing.T, st *store.Store, tenant store.TenantID, id uint) string {
	t.Helper()
	at := time.Now().Add(-5 * time.Minute)
	e := startTOTP(t, st, tenant, id, at)
	if _, err := st.InTenant(tenant).EnableTOTP(store.SystemAudit(store.AuditSourceSeed, fixtureAction), id, e.Token, codeAt(t, e.Secret, at), at); err != nil {
		t.Fatal(err)
	}
	return e.Secret
}

// signInStarted is the ticket of a sign-in of u whose password was right.
func signInStarted(t *testing.T, st *store.Store, u *store.User) string {
	t.Helper()
	ticket, _, _, err := st.InTenant(u.TenantID).BeginMFAChallenge(store.SystemAudit(store.AuditSourceSeed, fixtureAction), u, time.Now())
	if err != nil || ticket == "" {
		t.Fatalf("ticket %q, %v", ticket, err)
	}
	return ticket
}

// firstStepCase gives a right password of an account with a second factor.
var firstStepCase = auditCase{storage: "with a second factor", action: auth.AuditPasswordAccepted, deps: withAccountServices,
	signIn: &auditSignInCase{noSession: true},
	request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		u := signInAccount(t, rig.st, "second", "ann")
		enrollTOTP(t, rig.st, u.TenantID, u.ID)
		return "/api/v1/auth/login", signInBody(t, map[string]string{"username": "ann", "password": testPassword, "tenant": "second"}), userObject(u)
	}}

// secondStepCase finishes a sign-in to the tenant of slug with a code.
func secondStepCase(name, slug string) auditCase {
	return auditCase{storage: name, action: auth.AuditMFASignIn, deps: withAccountServices,
		signIn: &auditSignInCase{before: []string{"mfa_challenges", "mfa_factors", "mfa_totp_factors", "mfa_recovery_codes"}},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			u := signInAccount(t, rig.st, slug, "ann")
			secret := enrollTOTP(t, rig.st, u.TenantID, u.ID)
			return "/api/v1/auth/login/mfa", signInBody(t, map[string]string{"ticket": signInStarted(t, rig.st, u), "code": codeNow(t, secret), "tenant": slug}), userObject(u)
		}}
}

func forcedEnrollTicket(t *testing.T, st *store.Store, u *store.User) string {
	t.Helper()
	ticket, _, err := st.InTenant(u.TenantID).BeginMFAEnrollmentChallenge(store.SystemAudit(store.AuditSourceSeed, fixtureAction), u, time.Now())
	if err != nil || ticket == "" {
		t.Fatalf("enroll ticket %q, %v", ticket, err)
	}
	return ticket
}

func forcedEnrollStartCase(name, slug string) auditCase {
	return auditCase{storage: name, action: auth.AuditMFAEnrollStart, deps: withAccountServices, afterEffect: true,
		signIn: &auditSignInCase{noSession: true, before: []string{"mfa_challenges"}},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			u := signInAccount(t, rig.st, slug, "ann")
			return "/api/v1/auth/login/mfa/totp/enrollment", signInBody(t, map[string]string{"ticket": forcedEnrollTicket(t, rig.st, u), "tenant": slug}), userObject(u)
		}}
}

func forcedEnrollConfirmCase(name, slug string) auditCase {
	return auditCase{storage: name, action: auth.AuditMFAEnrollConfirm, deps: withAccountServices,
		signIn: &auditSignInCase{before: []string{"mfa_challenges", "mfa_factors", "mfa_totp_factors", "mfa_recovery_codes"}},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			u := signInAccount(t, rig.st, slug, "ann")
			ticket := forcedEnrollTicket(t, rig.st, u)
			e := startTOTP(t, rig.st, u.TenantID, u.ID, time.Now())
			return "/api/v1/auth/login/mfa/totp", signInBody(t, map[string]string{"ticket": ticket, "token": e.Token, "code": codeNow(t, e.Secret), "tenant": slug}), userObject(u)
		}}
}
