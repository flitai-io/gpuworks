package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// administrationRoutes are the covered routes that administer accounts and tenants, with
// the table each one writes.
func administrationRoutes() map[string]string {
	routes := map[string]string{}
	for route := range auditCases {
		_, pattern, _ := strings.Cut(route, " ")
		if strings.HasPrefix(pattern, "/api/v1/tenants") {
			routes[route] = "tenants"
			continue
		}
		if strings.HasPrefix(pattern, "/api/v1/platform-tokens") {
			routes[route] = "platform_tokens"
			continue
		}
		if strings.HasPrefix(pattern, "/api/v1/apikeys") {
			routes[route] = "api_keys"
			continue
		}
		if !strings.HasPrefix(pattern, "/api/v1/users") {
			continue
		}
		switch {
		case strings.Contains(pattern, "/identities"):
			routes[route] = "user_identities"
		case strings.HasSuffix(pattern, "/revoke-api-keys"):
			routes[route] = "api_keys"
		case strings.HasSuffix(pattern, "/mfa/reset"):
			routes[route] = "mfa_factors"
		case strings.HasSuffix(pattern, "/compute-container-quota"):
			routes[route] = "user_compute_container_quotas"
		default:
			routes[route] = "users"
		}
	}
	return routes
}

// administrationEvent is the event of the write of run to route.
func administrationEvent(t *testing.T, run auditCaseRun, route, result, code string) auditlog.Event {
	t.Helper()
	claims, err := run.rig.signer.Verify(run.rig.session)
	if err != nil {
		t.Fatal(err)
	}
	method, pattern, _ := strings.Cut(route, " ")
	tenant := run.object.tenant
	if tenant == 0 {
		tenant = store.DefaultTenantID
	}
	return auditlog.Event{TenantID: uint(tenant), ActorKind: store.AuditActorSession, ActorUserID: claims.UserID, ActorName: claims.Username,
		Action: auditRouteAction(method, pattern), ObjectKind: run.object.kind, ObjectID: run.object.id, ObjectName: run.object.name,
		Result: result, Code: code, ClientAddr: "192.0.2.1", CredentialRef: auth.SessionRef(claims.SessionID)}
}

// An administrator's write has the same answer and effect whether another
// storage takes its event, fails, or does not answer; what is lost is counted.
func TestAdministrationDoesNotDependOnTheAuditStorage(t *testing.T) {
	for route := range administrationRoutes() {
		c := auditCases[route][0]
		for name, storage := range map[string]struct {
			breaks func(*testing.T, *auditlogtest.Memory)
			lost   string
		}{
			"working": {func(*testing.T, *auditlogtest.Memory) {}, ""},
			"failing": {func(_ *testing.T, m *auditlogtest.Memory) { m.Fail(auditlogtest.OpAppend, errors.New("gone")) }, store.AuditDropFailed},
			"blocked": {func(t *testing.T, m *auditlogtest.Memory) { t.Cleanup(m.Block(auditlogtest.OpAppend)) }, store.AuditDropTimeout},
		} {
			t.Run(route+" "+name, func(t *testing.T) {
				t.Parallel() // each blocked one waits as long as an append may take
				st, memory := auditedStore(t)
				run := newAuditCaseRunOn(t, st, route, c)
				want := []auditlog.Event{administrationEvent(t, run, route, auditlog.ResultOK, "")}
				for _, run.object = range c.also {
					want = append(want, administrationEvent(t, run, route, auditlog.ResultOK, ""))
				}
				before := auditedTables(t, st)
				storage.breaks(t, memory)
				rec := run.send()
				if !c.succeeded(rec) {
					t.Fatalf("answered %d %s", rec.Code, rec.Body)
				}
				if c.objectID != nil {
					want[0].ObjectID = c.objectID(t, rec)
				}
				if c.alsoIDs != nil {
					for i, id := range c.alsoIDs(t, st, rec) {
						want[i+1].ObjectID = id
					}
				}
				changed := false
				for table, rows := range auditedTables(t, st) {
					changed = changed || rows != before[table]
				}
				if !changed {
					t.Error("the write did not happen")
				}
				if storage.lost == "" {
					wantEvents(t, recorded(t, st, memory), want)
					return
				}
				if counters, _ := st.AuditCounters(); counters.Dropped[storage.lost] != uint64(len(want)) || counters.Unreported != 0 {
					t.Errorf("counters = %+v, want %d %s", counters, len(want), storage.lost)
				}
			})
		}
	}
}

// A write whose commit has an unknown outcome claims nothing: one failed event
// names what the path does, in the caller's tenant.
func TestAnUnknownOutcomeOfAdministrationIsRecorded(t *testing.T) {
	for route, table := range administrationRoutes() {
		t.Run(route, func(t *testing.T) {
			st, memory := auditedStore(t)
			run := newAuditCaseRunOn(t, st, route, auditCases[route][0])
			want := administrationEvent(t, run, route, auditlog.ResultFailed, messages.ErrorClusterWriteOutcomeUnknown)
			want.ObjectName = "" // nobody looked it up
			if !strings.Contains(route, "{") {
				want.ObjectKind, want.ObjectID = "", ""
			}
			loseCommitOf(t, st, table)
			if rec := run.send(); answerCode(t, rec) != messages.ErrorClusterWriteOutcomeUnknown {
				t.Fatalf("answered %d %s", rec.Code, rec.Body)
			}
			wantEvents(t, auditedSignInRig{run.rig, memory}.eventsNow(), []auditlog.Event{want})
		})
	}
}

// administered is a rig with the account ann of tenant 2.
func administered(t *testing.T) (rig *tokenRig, memory *auditlogtest.Memory, ann *store.User) {
	t.Helper()
	st, memory := auditedStore(t)
	rig = newTokenRigOn(t, st, withAccountServices)
	return rig, memory, signInAccount(t, st, "second", "ann")
}

// Asking again for what an account is already leaves no event and none missed.
// A lock that has expired is still cleared, and that is recorded.
func TestAdministrationThatChangesNothing(t *testing.T) {
	rig, memory, ann := administered(t)
	var want []auditlog.Event
	send := func(change, body, name string) {
		t.Helper()
		method := http.MethodPost
		if change == "display-name" {
			method = http.MethodPut
		}
		path := fmt.Sprintf("/api/v1/users/%d/%s?tenant_id=2", ann.ID, change)
		if rec := rig.do(rig.session, method, path, body); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", change, body, rec.Code, rec.Body)
		}
		if name != "" {
			want = append(want, auditlog.Event{TenantID: 2, Action: name})
		}
	}
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	for _, w := range []struct{ change, body, name string }{
		{"enable", "", ""},
		{"unlock", "", ""},
		{"revoke-admin", "", ""},
		{"revoke-api-keys", "", ""},
		{"mfa/reset", "", ""},
		{"display-name", `{"display_name":""}`, ""},
		{"disable", "", auth.AuditUserDisable},
		{"disable", "", ""},
		{"lock", `{"reason":"policy"}`, auth.AuditUserLock},
		{"lock", `{"reason":"policy"}`, ""},
		{"lock", `{"reason":"admin"}`, auth.AuditUserLock},
		{"lock", `{"reason":"admin","until":"` + until + `"}`, auth.AuditUserLock},
		{"lock", `{"reason":"admin","until":"` + until + `"}`, ""},
		{"grant-admin", "", auth.AuditUserGrantAdmin},
		{"grant-admin", "", ""},
		{"display-name", `{"display_name":"Ann"}`, auth.AuditUserSetDisplayName},
		{"display-name", `{"display_name":" Ann "}`, ""},
	} {
		send(w.change, w.body, w.name)
	}
	past := time.Now().UTC().Add(-time.Hour)
	if err := rig.st.DB().Exec("UPDATE users SET locked_at = ?, locked_until = ? WHERE id = ?", past, past.Add(time.Minute), ann.ID).Error; err != nil {
		t.Fatal(err)
	}
	send("unlock", "", auth.AuditUserUnlock)
	send("unlock", "", "")
	got := recorded(t, rig.st, memory)
	for i, e := range got {
		if e.ObjectID != fmt.Sprint(ann.ID) || e.ObjectName != "ann" || e.Result != auditlog.ResultOK {
			t.Errorf("event %d = %+v", i, e)
		}
		got[i] = auditlog.Event{TenantID: e.TenantID, Action: e.Action}
	}
	wantEvents(t, got, want)
}

// A refusal is in the record of whoever asked, not of the tenant or the account
// they named, and says what was asked for.
func TestRefusedAdministrationIsFiledInTheCallersTenant(t *testing.T) {
	rig, memory, ann := administered(t)
	platform := rig.session
	boss := tenantAdministrator(t, rig, ann)
	by := func(bearer string, action, id, code string) auditlog.Event {
		claims, err := rig.signer.Verify(bearer)
		if err != nil {
			t.Fatal(err)
		}
		e := auditlog.Event{TenantID: 1, ActorKind: store.AuditActorSession, ActorUserID: claims.UserID, ActorName: claims.Username, Action: action,
			Result: auditlog.ResultRefused, Code: code, ClientAddr: "192.0.2.1", CredentialRef: auth.SessionRef(claims.SessionID)}
		if claims.UserID == boss.ID {
			e.TenantID = 2
		}
		if id != "" {
			e.ObjectKind, e.ObjectID = "user", id
		}
		return e
	}
	var want []auditlog.Event
	for _, c := range []struct{ bearer, path, body, action, id, code string }{
		{rig.session, "/1/disable?tenant_id=1", "", auth.AuditUserDisable, "1", ErrorActionNotAllowed},
		{rig.session, "/1/grant-admin", "", auth.AuditUserGrantAdmin, "1", ErrorUserNotFound}, // of another tenant
		{rig.session, "?tenant_id=1", `{"username":"` + auditSentinel + `"}`, auth.AuditUserCreate, "", ErrorActionNotAllowed},
		{rig.session, "", `{"username":"ann"}`, auth.AuditUserCreate, "", messages.ErrorIdentityUsernameTaken},
		{platform, "/99/lock?tenant_id=2", `{"reason":"admin"}`, auth.AuditUserLock, "99", ErrorUserNotFound},
		{platform, "/1/password", `{"password":"` + auditSentinel + `"}`, auth.AuditUserResetPassword, "1", ErrorOwnPasswordReset},
		{platform, "/1/disable", "", auth.AuditUserDisable, "1", ErrorLastLocalAdmin},
		{platform, "/1/mfa/reset", "", auth.AuditUserResetMFA, "1", ErrorOwnMFAReset},
	} {
		if rec := rig.do(c.bearer, http.MethodPost, "/api/v1/users"+c.path, c.body); answerCode(t, rec) != c.code {
			t.Fatalf("%s = %d %s, want %s", c.path, rec.Code, rec.Body, c.code)
		}
		want = append(want, by(c.bearer, c.action, c.id, c.code))
	}
	wantEvents(t, recorded(t, rig.st, memory), want)
}

// No column of any event of an account's administration holds a password, a
// key, the subject or the source of an identity, or a name that was refused.
func TestAdministrationEventsHoldNoSecret(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := newTokenRigOn(t, st, withAccountServices)
	ann := signInAccount(t, st, "second", "ann")
	key, err := st.InTenant(2).CreateAPIKey(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "ann-key", ann.ID)
	if err != nil {
		t.Fatal(err)
	}
	had := len(auditRows(t, st))
	const first, reset, subject, refused = "first-Password-of-bob-1", "reset-Password-of-ann-1", "subject-0f3e", "strange\u0007name"
	account := fmt.Sprintf("/api/v1/users/%d", ann.ID)
	link := `{"source":"corp_directory","subject":"` + subject + `"}`
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/api/v1/users", `{"username":"bob","password":"` + first + `"}`, http.StatusCreated},
		{http.MethodPost, "/api/v1/users", `{"username":"strange\u0007name"}`, http.StatusBadRequest},
		{http.MethodPost, account + "/password", `{"password":"` + reset + `"}`, http.StatusOK},
		{http.MethodPost, account + "/identities", link, http.StatusCreated},
		{http.MethodPost, account + "/identities", link, http.StatusConflict},
		{http.MethodDelete, account + "/identities/1", "", http.StatusNoContent},
		{http.MethodPost, account + "/revoke-api-keys", "", http.StatusOK},
	} {
		if rec := rig.do(rig.session, c.method, c.path+"?tenant_id=2", c.body); rec.Code != c.status {
			t.Fatalf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	u, err := st.InTenant(2).UserByID(ann.ID)
	if err != nil {
		t.Fatal(err)
	}
	noSecretInEvents(t, st, had+6, []string{first, reset, subject, refused, "strange", "corp_directory", key, store.HashToken(key), u.PasswordHash})
	for _, row := range auditRows(t, st)[had:] {
		for column, value := range row {
			if strings.Contains(value, key[:auth.APIKeyPrefixLen]) {
				t.Errorf("%s of %s holds the key prefix: %q", column, row["action"], value)
			}
		}
	}
}
