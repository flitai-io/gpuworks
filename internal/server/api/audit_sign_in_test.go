package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// auditedSignInRig is a server with an identity source whose events are in memory.
type auditedSignInRig struct {
	*tokenRig
	memory *auditlogtest.Memory
}

func newAuditedSignInRig(t *testing.T, with ...func(*Deps)) auditedSignInRig {
	t.Helper()
	st, memory := auditedStore(t)
	return auditedSignInRig{newTokenRigOn(t, st, append([]func(*Deps){withIdentitySource}, with...)...), memory}
}

// eventsNow are the events stored so far: those that do not wait for the next
// batch of refusals.
func (r auditedSignInRig) eventsNow() []auditlog.Event {
	got := r.memory.Events()
	for i := range got {
		got[i].At, got[i].RequestID = 0, ""
	}
	return got
}

func (r auditedSignInRig) login(t *testing.T, slug, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	return r.do("", http.MethodPost, "/api/v1/auth/login", signInBody(t, map[string]string{"username": username, "password": password, "tenant": slug}))
}

func (r auditedSignInRig) complete(ticket string) *httptest.ResponseRecorder {
	req := httptestRequest(http.MethodGet, "/api/v1/auth/complete?ticket="+ticket, "")
	req.Header.Set("Cookie", acmeCookie)
	return serve(r.h, req)
}

// signInEvent is the event of a sign-in of u without a session.
func signInEvent(u *store.User, action, result, code string) auditlog.Event {
	return auditlog.Event{TenantID: uint(u.TenantID), ActorKind: store.AuditActorSession, ActorUserID: u.ID, ActorName: u.Username,
		Action: action, ObjectKind: "user", ObjectID: fmt.Sprint(u.ID), ObjectName: u.Username, Result: result, Code: code, ClientAddr: "192.0.2.1"}
}

// opened is e of the session the answer opened.
func opened(t *testing.T, e auditlog.Event, rec *httptest.ResponseRecorder) auditlog.Event {
	t.Helper()
	e.CredentialRef = auth.SessionRef(store.HashToken(sessionOf(t, rec).Value))
	return e
}

func disableTenant(t *testing.T, st *store.Store, id store.TenantID) {
	t.Helper()
	if err := st.DB().Exec("UPDATE tenants SET disabled_at = ?, disable_reason = 'admin' WHERE id = ?", time.Now().UTC(), id).Error; err != nil {
		t.Fatal(err)
	}
}

// A refused sign-in to an account that exists leaves one event on it, in its
// tenant, with the code of the answer, by password and through an identity
// source.
func TestFailedSignInsOfKnownAccounts(t *testing.T) {
	disable := func(t *testing.T, st *store.Store, u *store.User) {
		if err := st.DB().Exec("UPDATE users SET disabled_at = ? WHERE id = ?", time.Now().UTC(), u.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	lock := func(t *testing.T, st *store.Store, u *store.User) {
		if err := st.DB().Exec("UPDATE users SET locked_at = ?, lock_reason = 'admin' WHERE id = ?", time.Now().UTC().Add(-time.Minute), u.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	tenantOff := func(t *testing.T, st *store.Store, u *store.User) { disableTenant(t, st, u.TenantID) }
	for _, c := range []struct {
		code      string
		password  string
		connector bool
		change    func(*testing.T, *store.Store, *store.User)
	}{
		{code: ErrorInvalidCredentials, password: "not-the-password"},
		{code: ErrorUserDisabled, change: disable},
		{code: messages.ErrorAccountLocked, change: lock},
		{code: ErrorTenantDisabled, change: tenantOff},
		{code: ErrorUserDisabled, change: disable, connector: true},
		{code: messages.ErrorAccountLocked, change: lock, connector: true},
		{code: ErrorTenantDisabled, change: tenantOff, connector: true},
	} {
		t.Run(fmt.Sprintf("%s, connector %v", c.code, c.connector), func(t *testing.T) {
			rig := newAuditedSignInRig(t)
			u := signInAccount(t, rig.st, "second", "ann")
			ticket := ""
			if c.connector {
				ticket = signInTicket(t, rig.tokenRig, u)
			}
			if c.change != nil {
				c.change(t, rig.st, u)
			}
			if c.connector {
				if rec := rig.complete(ticket); rec.Header().Get("Location") == "/" || refusalCookie(rec) == nil {
					t.Fatalf("completion = %d %q", rec.Code, rec.Header().Get("Location"))
				}
			} else {
				password := testPassword
				if c.password != "" {
					password = c.password
				}
				if rec := rig.login(t, "second", "ann", password); answerCode(t, rec) != c.code {
					t.Fatalf("login = %d %s, want %s", rec.Code, rec.Body, c.code)
				}
			}
			wantEvents(t, recorded(t, rig.st, rig.memory), []auditlog.Event{signInEvent(u, auth.AuditSignIn, auditlog.ResultRefused, c.code)})
		})
	}
	t.Run("local passwords are off", func(t *testing.T) {
		rig := newAuditedSignInRig(t)
		u := signInAccount(t, rig.st, "", "ann")
		rig.h = Router(rig.deps, auth.SessionPolicy{LocalPassword: auth.LocalPasswordLocalAdmin})
		if rec := rig.login(t, "", "ann", testPassword); answerCode(t, rec) != ErrorLocalPasswordDisabled {
			t.Fatalf("login = %d %s", rec.Code, rec.Body)
		}
		wantEvents(t, recorded(t, rig.st, rig.memory), []auditlog.Event{signInEvent(u, auth.AuditSignIn, auditlog.ResultRefused, ErrorLocalPasswordDisabled)})
	})
	// Locked after its ticket was redeemed: the session refuses it.
	t.Run("between the ticket and the session", func(t *testing.T) {
		var u store.User
		rig := newAuditedSignInRig(t, func(d *Deps) { d.Extensions.Accounts = fakeRedeemer{user: &u} })
		u = *signInAccount(t, rig.st, "second", "ann")
		lock(t, rig.st, &u)
		if rec := rig.complete("t"); rec.Header().Get("Location") == "/" {
			t.Fatalf("completion = %d", rec.Code)
		}
		wantEvents(t, recorded(t, rig.st, rig.memory), []auditlog.Event{signInEvent(&u, auth.AuditSignIn, auditlog.ResultRefused, messages.ErrorAccountLocked)})
	})
}

// What names no account leaves nothing: a typed name may be a password.
func TestUnknownNamesAndSlugsLeaveNothing(t *testing.T) {
	rig := newAuditedSignInRig(t)
	signInAccount(t, rig.st, "second", "ann")
	for _, c := range []struct{ slug, username string }{{"", "nobody"}, {"", "ann"}, {"second", testPassword}, {"nowhere", "admin"}} {
		if rec := rig.login(t, c.slug, c.username, testPassword); answerCode(t, rec) != ErrorInvalidCredentials {
			t.Fatalf("%s at %q = %d %s", c.username, c.slug, rec.Code, rec.Body)
		}
	}
	if rec := rig.complete("no-such-ticket"); rec.Header().Get("Location") == "/" {
		t.Fatalf("completion = %d", rec.Code)
	}
	wantEvents(t, recorded(t, rig.st, rig.memory), nil)
}

// throttledLogin is the login of a server that throttles 192.0.2.1.
func throttledLogin(st *store.Store) http.Handler {
	now := time.Now()
	a := &apiHandlers{d: Deps{Store: st, AuthSigner: &auth.TokenSigner{}}, loginThrottle: loginThrottle{entries: map[string]*loginAttemptState{
		"ip:192.0.2.1": {failures: loginFailureAllowance, blockedUntil: now.Add(time.Hour), touched: now}}}}
	return middleware.RequestID(answerScope(http.HandlerFunc(a.login)))
}

// countReads counts the queries on st's pools, by table.
func countReads(t *testing.T, st *store.Store) func() map[string]int {
	t.Helper()
	reads := map[string]int{}
	seen := map[*gorm.DB]bool{}
	for _, db := range []*gorm.DB{st.DB(), st.ReadDB()} {
		if seen[db] {
			continue
		}
		seen[db] = true
		if err := db.Callback().Query().After("gorm:query").Register("test:reads", func(tx *gorm.DB) { reads[tx.Statement.Table]++ }); err != nil {
			t.Fatal(err)
		}
	}
	return func() map[string]int {
		got := reads
		reads = map[string]int{}
		return got
	}
}

// A throttled sign-in is recorded for an account that exists. The server makes
// the same single read for a name, or a tenant, that does not, so the time of
// the answer tells neither; and none once the address has used up its budget,
// or without audit events.
func TestThrottledSignInDoesTheSameReadsForKnownAndUnknownNames(t *testing.T) {
	st, memory := auditedStore(t)
	u := signInAccount(t, st, "second", "ann")
	h, reads := throttledLogin(st), countReads(t, st)
	login := func(slug, name string) map[string]int {
		t.Helper()
		reads()
		rec := serve(h, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(signInBody(t, map[string]string{"username": name, "password": "x", "tenant": slug}))))
		if rec.Code != http.StatusTooManyRequests || answerCode(t, rec) != ErrorLoginThrottled {
			t.Fatalf("login = %d %s", rec.Code, rec.Body)
		}
		return reads()
	}
	for _, c := range [][2]string{{"second", "ann"}, {"second", "nobody"}, {"nowhere", "ann"}} {
		if got := login(c[0], c[1]); got["users"] != 1 {
			t.Errorf("%q made the reads %v, want one of users", c, got)
		}
	}
	const burst = 20
	for range burst - 3 {
		login("second", "nobody")
	}
	for _, name := range []string{"ann", "nobody"} {
		if got := login("second", name); got["users"] != 0 {
			t.Errorf("%s over the limit made the reads %v", name, got)
		}
	}
	if c, _ := st.AuditCounters(); c.Dropped[store.AuditDropRateLimited] != 2 {
		t.Errorf("dropped %v, want two over the limit", c.Dropped)
	}
	_ = st.Close()
	got := memory.Events()
	for i := range got {
		got[i].At, got[i].RequestID = 0, ""
	}
	wantEvents(t, got, []auditlog.Event{signInEvent(u, auth.AuditSignIn, auditlog.ResultRefused, ErrorLoginThrottled)})

	plain := managementSessionTestStore(t)
	h, reads = throttledLogin(plain), countReads(t, plain)
	if got := login("", "admin"); len(got) != 0 {
		t.Errorf("without audit events a throttled sign-in reads %v", got)
	}
}

// loseCommitOf makes the commit of the next write of table one whose outcome
// is unknown, though it took effect.
func loseCommitOf(t *testing.T, st *store.Store, table string) {
	t.Helper()
	db := st.DB()
	plain := db.Statement.ConnPool
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	commits := &unknownCommits{DB: pool, kept: true, as: errUnknownOutcome}
	db.Statement.ConnPool = commits
	injected := false
	lose := func(tx *gorm.DB) {
		if tx.Statement.Table == table && !injected {
			injected, commits.left = true, 1
		}
	}
	cb := db.Callback()
	if err := errors.Join(cb.Create().Before("gorm:create").Register("test:lose", lose), cb.Update().Before("gorm:update").Register("test:lose", lose),
		cb.Delete().Before("gorm:delete").Register("test:lose", lose)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !injected || commits.left != 0 {
			t.Errorf("no commit of %s was lost", table)
		}
		db.Statement.ConnPool = plain
	})
}

// A session whose making or ending has an unknown outcome leaves one failed
// event on its account and no ok, also when its refusals used up their budget.
func TestAnUnknownOutcomeOfASessionIsRecorded(t *testing.T) {
	for _, how := range []string{"login", "complete", "logout"} {
		t.Run(how, func(t *testing.T) {
			rig := newAuditedSignInRig(t)
			u := signInAccount(t, rig.st, "second", "ann")
			by := store.SystemAudit(store.AuditSourceSeed, fixtureAction)
			for range 30 {
				rig.st.RecordRefusal(by, store.UserAuditObject(u), store.AuditResultRefused, "X", store.RefusalOfAccount(u.TenantID, u.ID))
			}
			want := signInEvent(u, auth.AuditSignIn, auditlog.ResultFailed, messages.ErrorClusterWriteOutcomeUnknown)
			switch how {
			case "login":
				loseCommitOf(t, rig.st, "management_sessions")
				if rec := rig.login(t, "second", "ann", testPassword); answerCode(t, rec) != messages.ErrorClusterWriteOutcomeUnknown {
					t.Fatalf("login = %d %s", rec.Code, rec.Body)
				}
			case "complete":
				ticket := signInTicket(t, rig.tokenRig, u)
				loseCommitOf(t, rig.st, "management_sessions")
				if rec := rig.complete(ticket); rec.Header().Get("Location") == "/" {
					t.Fatalf("completion = %d", rec.Code)
				}
			case "logout":
				cookie := sessionCookie(t, rig.st, u)
				want.Action, want.CredentialRef = auth.AuditSignOut, auth.SessionRef(store.HashToken(cookie.Value))
				loseCommitOf(t, rig.st, "management_sessions")
				req := httptestRequest(http.MethodPost, "/api/v1/auth/logout", "")
				req.AddCookie(cookie)
				if rec := serve(rig.h, req); answerCode(t, rec) != messages.ErrorClusterWriteOutcomeUnknown {
					t.Fatalf("logout = %d %s", rec.Code, rec.Body)
				}
			}
			wantEvents(t, rig.eventsNow(), []auditlog.Event{want})
		})
	}
}

// A sign-in whose bearer token cannot be made ends the session it had opened,
// and says all three.
func TestAFailedTokenSigningIsRecorded(t *testing.T) {
	rig := newAuditedSignInRig(t, func(d *Deps) { d.AuthSigner = &auth.TokenSigner{} })
	u := signInAccount(t, rig.st, "", "ann")
	if rec := rig.login(t, "", "ann", testPassword); rec.Code != http.StatusInternalServerError {
		t.Fatalf("login = %d %s", rec.Code, rec.Body)
	}
	got := recorded(t, rig.st, rig.memory)
	in, out := signInEvent(u, auth.AuditSignIn, auditlog.ResultOK, ""), signInEvent(u, auth.AuditSignOut, auditlog.ResultOK, "")
	if len(got) > 0 {
		in.CredentialRef = got[0].CredentialRef
		out.CredentialRef = in.CredentialRef
	}
	if !strings.HasPrefix(in.CredentialRef, "s:") {
		t.Errorf("the session has the reference %q", in.CredentialRef)
	}
	wantEvents(t, got, []auditlog.Event{in, out, signInEvent(u, auth.AuditSignIn, auditlog.ResultFailed, messages.ErrorInternal)})
}

// Each session a sign-out ends has an event with its own reference; one that
// is gone, or none at all, is no change and not a forgotten event.
func TestSignOutRecordsEachSessionItEnds(t *testing.T) {
	rig := newAuditedSignInRig(t)
	u := signInAccount(t, rig.st, "second", "ann")
	cookie := sessionCookie(t, rig.st, u)
	claims, err := rig.signer.Verify(rig.session)
	if err != nil {
		t.Fatal(err)
	}
	logout := func(cookie *http.Cookie, bearer string) {
		t.Helper()
		req := httptestRequest(http.MethodPost, "/api/v1/auth/logout", bearer)
		req.Header.Del("Authorization")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if rec := serve(rig.h, req); rec.Code != http.StatusOK {
			t.Fatalf("logout = %d %s", rec.Code, rec.Body)
		}
	}
	logout(cookie, rig.session)
	logout(cookie, rig.session)
	logout(nil, "")
	first := signInEvent(u, auth.AuditSignOut, auditlog.ResultOK, "")
	first.CredentialRef = auth.SessionRef(store.HashToken(cookie.Value))
	second := signInEvent(&store.User{TenantID: 1, ID: claims.UserID, Username: "admin"}, auth.AuditSignOut, auditlog.ResultOK, "")
	second.CredentialRef = auth.SessionRef(claims.SessionID)
	wantEvents(t, recorded(t, rig.st, rig.memory), []auditlog.Event{first, second})
}

// Whoever signs in does not depend on the storage of the events: it may fail,
// or not answer at all. The lost event is counted.
func TestSignInDoesNotDependOnTheAuditStorage(t *testing.T) {
	for name, c := range map[string]struct {
		breaks func(*auditlogtest.Memory)
		reason string
	}{
		"failing": {func(m *auditlogtest.Memory) { m.Fail(auditlogtest.OpAppend, errors.New("gone")) }, store.AuditDropFailed},
		"blocked": {func(m *auditlogtest.Memory) { t.Cleanup(m.Block(auditlogtest.OpAppend)) }, store.AuditDropTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newAuditedSignInRig(t)
			u := signInAccount(t, rig.st, "", "ann")
			ticket := signInTicket(t, rig.tokenRig, u)
			c.breaks(rig.memory)
			sessionOf(t, rig.login(t, "", "ann", testPassword))
			rec := rig.complete(ticket)
			sessionOf(t, rec)
			if counters, _ := rig.st.AuditCounters(); counters.Dropped[c.reason] != 2 || counters.Unreported != 0 {
				t.Errorf("counters = %+v, want two %s", counters, c.reason)
			}
		})
	}
}

// No column of any event of signing in and out holds a password, a session or
// its hash, a bearer token, a ticket or the subject at the identity source.
func TestSignInEventsHoldNoSecret(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := auditedSignInRig{tokenRig: newTokenRigOn(t, st, withIdentitySource)}
	u := signInAccount(t, st, "", "ann")
	ticket := signInTicket(t, rig.tokenRig, u)
	const wrong = "a-wrong-password-of-ann"
	rig.login(t, "", "ann", wrong)
	in := rig.login(t, "", "ann", testPassword)
	done := rig.complete(ticket)
	bearer := decodeToken(t, in)
	if rec := rig.do(bearer, http.MethodPost, "/api/v1/auth/logout", ""); rec.Code != http.StatusOK {
		t.Fatalf("logout = %d %s", rec.Code, rec.Body)
	}
	secrets := []string{testPassword, wrong, ticket, store.HashToken(ticket), bearer, auditSentinel, u.PasswordHash}
	for _, rec := range []*httptest.ResponseRecorder{in, done} {
		value := sessionOf(t, rec).Value
		secrets = append(secrets, value, store.HashToken(value))
	}
	noSecretInEvents(t, st, 4, secrets)
}

// noSecretInEvents waits for the refusals and fails when one of at least n
// events holds one of secrets.
func noSecretInEvents(t *testing.T, st *store.Store, n int, secrets []string) {
	t.Helper()
	var rows []map[string]string
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if rows = auditRows(t, st); len(rows) >= n+1 || time.Now().After(deadline) {
			break
		}
	}
	if len(rows) < n+1 { // the fixture's session has one
		t.Fatalf("%d events, want at least %d: %v", len(rows), n+1, rows)
	}
	for _, row := range rows {
		for column, value := range row {
			for _, secret := range secrets {
				if strings.Contains(value, secret) {
					t.Errorf("%s of %s holds a secret: %q", column, row["action"], value)
				}
			}
		}
	}
}

func decodeToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	_, after, ok := strings.Cut(rec.Body.String(), `"token":"`)
	token, _, end := strings.Cut(after, `"`)
	if !ok || !end || token == "" {
		t.Fatalf("no token in %d %s", rec.Code, rec.Body)
	}
	return token
}
