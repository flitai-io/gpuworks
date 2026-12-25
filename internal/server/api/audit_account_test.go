package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func (r auditedSignInRig) secondStep(t *testing.T, slug, ticket, code string) *httptest.ResponseRecorder {
	t.Helper()
	return r.do("", http.MethodPost, "/api/v1/auth/login/mfa", signInBody(t, map[string]string{"ticket": ticket, "code": code, "tenant": slug}))
}

// wrongCode is six digits that are no code of secret now.
func wrongCode(t *testing.T, secret string) string {
	t.Helper()
	taken := map[string]bool{}
	for step := -3; step <= 3; step++ {
		taken[codeAt(t, secret, time.Now().Add(time.Duration(step)*30*time.Second))] = true
	}
	for _, code := range []string{"000000", "111111", "222222", "333333", "444444", "555555", "666666", "777777"} {
		if !taken[code] {
			return code
		}
	}
	t.Fatal("every code is taken")
	return ""
}

// A refused second step leaves one event on the account its ticket names, and
// a ticket nobody knows none.
func TestRefusedSecondStepsAreRecorded(t *testing.T) {
	for _, c := range []struct {
		name, code string
		change     string // of the account, after its ticket was made
		wrong      bool
		throttled  bool
	}{
		{name: "a wrong code", code: ErrorMFACodeInvalid, wrong: true},
		{name: "a disabled account", code: ErrorUserDisabled, change: "UPDATE users SET disabled_at = ? WHERE id = ?"},
		{name: "a locked account", code: messages.ErrorAccountLocked, change: "UPDATE users SET locked_at = ?, lock_reason = 'admin' WHERE id = ?"},
		{name: "a throttled address", code: ErrorLoginThrottled, throttled: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rig := newAuditedSignInRig(t, withAccountServices)
			u := signInAccount(t, rig.st, "second", "ann")
			secret := enrollTOTP(t, rig.st, u.TenantID, u.ID)
			ticket := signInStarted(t, rig.st, u)
			if c.change != "" {
				if err := rig.st.DB().Exec(c.change, time.Now().UTC().Add(-time.Minute), u.ID).Error; err != nil {
					t.Fatal(err)
				}
			}
			if c.throttled {
				for range loginFailureAllowance + 1 { // of a name nobody has: no events
					rig.login(t, "second", "nobody", "x")
				}
			}
			code := codeNow(t, secret)
			if c.wrong {
				code = wrongCode(t, secret)
			}
			if rec := rig.secondStep(t, "second", ticket, code); answerCode(t, rec) != c.code {
				t.Fatalf("second step = %d %s, want %s", rec.Code, rec.Body, c.code)
			}
			if c.wrong {
				var attempts int
				if err := rig.st.DB().Table("mfa_challenges").Select("attempts").Scan(&attempts).Error; err != nil || attempts != 1 {
					t.Errorf("%d attempts counted, %v, want 1", attempts, err)
				}
			}
			wantEvents(t, recorded(t, rig.st, rig.memory), []auditlog.Event{signInEvent(u, auth.AuditMFASignIn, auditlog.ResultRefused, c.code)})
		})
	}
	t.Run("an unknown and an expired ticket", func(t *testing.T) {
		rig := newAuditedSignInRig(t, withAccountServices)
		u := signInAccount(t, rig.st, "second", "ann")
		secret := enrollTOTP(t, rig.st, u.TenantID, u.ID)
		ticket := signInStarted(t, rig.st, u)
		if err := rig.st.DB().Exec("UPDATE mfa_challenges SET expires_at = ?", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
		for _, ticket := range []string{ticket, "no-such-ticket"} {
			if rec := rig.secondStep(t, "second", ticket, codeNow(t, secret)); answerCode(t, rec) != ErrorMFAChallengeInvalid {
				t.Fatalf("second step = %d %s", rec.Code, rec.Body)
			}
		}
		wantEvents(t, recorded(t, rig.st, rig.memory), nil)
	})
}

// Both steps of a sign-in with a second factor leave their event: the first
// has no session yet, the second has the session's reference.
func TestASignInWithASecondFactorLeavesTwoEvents(t *testing.T) {
	rig := newAuditedSignInRig(t, withAccountServices)
	u := signInAccount(t, rig.st, "second", "ann")
	secret := enrollTOTP(t, rig.st, u.TenantID, u.ID)
	rec := rig.login(t, "second", "ann", testPassword)
	var next struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &next); err != nil || next.Ticket == "" {
		t.Fatalf("login = %d %s", rec.Code, rec.Body)
	}
	done := rig.secondStep(t, "second", next.Ticket, codeNow(t, secret))
	if done.Code != http.StatusOK {
		t.Fatalf("second step = %d %s", done.Code, done.Body)
	}
	wantEvents(t, recorded(t, rig.st, rig.memory), []auditlog.Event{
		signInEvent(u, auth.AuditPasswordAccepted, auditlog.ResultOK, ""),
		opened(t, signInEvent(u, auth.AuditMFASignIn, auditlog.ResultOK, ""), done),
	})
}

// An unknown outcome of either step leaves one failed event of that step.
func TestAnUnknownOutcomeOfASecondFactorIsRecorded(t *testing.T) {
	for _, action := range []string{auth.AuditPasswordAccepted, auth.AuditMFASignIn} {
		t.Run(action, func(t *testing.T) {
			rig := newAuditedSignInRig(t, withAccountServices)
			u := signInAccount(t, rig.st, "second", "ann")
			secret := enrollTOTP(t, rig.st, u.TenantID, u.ID)
			var rec *httptest.ResponseRecorder
			if action == auth.AuditPasswordAccepted {
				loseCommitOf(t, rig.st, "mfa_challenges")
				rec = rig.login(t, "second", "ann", testPassword)
			} else {
				ticket := signInStarted(t, rig.st, u)
				loseCommitOf(t, rig.st, "mfa_challenges")
				rec = rig.secondStep(t, "second", ticket, codeNow(t, secret))
			}
			if answerCode(t, rec) != messages.ErrorClusterWriteOutcomeUnknown {
				t.Fatalf("answer = %d %s", rec.Code, rec.Body)
			}
			wantEvents(t, rig.eventsNow(), []auditlog.Event{signInEvent(u, action, auditlog.ResultFailed, messages.ErrorClusterWriteOutcomeUnknown)})
		})
	}
}

// Marking notices again, marking them on a server without notices and setting
// the display name an account has change nothing: no event, and none missed.
func TestOwnAccountWritesThatChangeNothing(t *testing.T) {
	rig := newAuditedSignInRig(t, withAccountServices)
	send := func(method, path, body string, status int) {
		t.Helper()
		if rec := rig.do(rig.session, method, path, body); rec.Code != status {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}
	}
	for range 2 {
		send(http.MethodPost, "/api/v1/notices/read", `{"ids":["cve-1"]}`, http.StatusNoContent)
		send(http.MethodPut, "/api/v1/auth/display-name", `{"display_name":"Ann"}`, http.StatusOK)
	}
	rig.deps.Notices = nil
	rig.h = Router(rig.deps)
	send(http.MethodPost, "/api/v1/notices/read", `{"ids":["cve-2"]}`, http.StatusNoContent)
	if n := unreported(rig.st); n != 0 {
		t.Errorf("%d requests were counted as unreported", n)
	}
	var got []string
	for _, e := range recorded(t, rig.st, rig.memory) {
		got = append(got, e.Action+" "+e.Result)
	}
	if len(got) != 2 || got[0] != auth.AuditNoticesRead+" ok" || got[1] != auth.AuditDisplayName+" ok" {
		t.Errorf("events = %q, want one of each", got)
	}
}

// No column of any event of a second factor or a password change holds a
// password, a code's secret, the address of the authenticator app, an
// enrollment token or a sign-in ticket, whether the request succeeds or not.
func TestOwnAccountEventsHoldNoSecret(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := auditedSignInRig{tokenRig: newTokenRigOn(t, st, withAccountServices)}
	const newPassword = "gpuworks-new-test-password-2026"
	secrets := []string{testPassword, newPassword, auditSentinel}
	answer := func(rec *httptest.ResponseRecorder, status int) map[string]any {
		t.Helper()
		out := map[string]any{}
		if rec.Code != status || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("answer = %d %s, want %d", rec.Code, rec.Body, status)
		}
		return out
	}
	own := func(path string, body map[string]string, status int) map[string]any {
		t.Helper()
		return answer(rig.do(rig.session, http.MethodPost, path, signInBody(t, body)), status)
	}
	e := own("/api/v1/auth/mfa/totp/enrollment", nil, http.StatusOK)
	secret, token := e["secret"].(string), e["token"].(string)
	secrets = append(secrets, secret, token, e["otpauth_uri"].(string))
	own("/api/v1/auth/mfa/totp", map[string]string{"token": token, "code": wrongCode(t, secret), "current_password": testPassword}, http.StatusBadRequest)
	own("/api/v1/auth/mfa/totp", map[string]string{"token": token, "code": codeNow(t, secret), "current_password": testPassword}, http.StatusOK)
	ticket := answer(rig.login(t, "", "admin", testPassword), http.StatusOK)["ticket"].(string)
	secrets = append(secrets, ticket, store.HashToken(ticket))
	answer(rig.secondStep(t, "", ticket, wrongCode(t, secret)), http.StatusUnauthorized)
	own("/api/v1/auth/password", map[string]string{"current_password": auditSentinel, "new_password": newPassword}, http.StatusBadRequest)
	own("/api/v1/auth/password", map[string]string{"current_password": testPassword, "new_password": newPassword}, http.StatusOK)
	noSecretInEvents(t, st, 7, secrets)
}
