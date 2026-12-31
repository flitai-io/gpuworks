package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func createdAPIKeyPrefix(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode key response: %v (%s)", err, rec.Body)
	}
	return auth.PrefixOf(body.Key)
}

func signInPlatformAccount(t *testing.T, rig *tokenRig, second bool) store.TenantID {
	t.Helper()
	if !second {
		return store.DefaultTenantID
	}
	ann := signInAccount(t, rig.st, "second", "ann")
	tenantAdministrator(t, rig, ann)
	return ann.TenantID
}

func platformTokenCases(del bool) []auditCase {
	one := func(where string, second bool) auditCase {
		return auditCase{storage: where, request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			tenant := signInPlatformAccount(t, rig, second)
			claims, err := rig.signer.Verify(rig.session)
			if err != nil {
				t.Fatal(err)
			}
			if !del {
				return "/api/v1/platform-tokens", `{"name":"ci","scope":"read"}`, auditCaseObject{kind: "platform_token", id: "1", name: "ci", tenant: tenant}
			}
			_, row, err := rig.st.InTenant(tenant).CreatePlatformToken(fixtureAudit(), claims.UserID, "ci", store.PlatformTokenRead, nil)
			prepared(t, "", err)
			return fmt.Sprintf("/api/v1/platform-tokens/%d", row.ID), "", auditCaseObject{kind: "platform_token", id: fmt.Sprint(row.ID), name: "ci", tenant: tenant}
		}}
	}
	return []auditCase{one("the default tenant", false), one("another tenant", true)}
}

func createAPIKeyCases() []auditCase {
	one := func(where string, second bool, body string) auditCase {
		return auditCase{storage: where, objectID: createdAPIKeyPrefix, request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			tenant := signInPlatformAccount(t, rig, second)
			return "/api/v1/apikeys", body, auditCaseObject{kind: "api_key", name: "ci", tenant: tenant}
		}}
	}
	return []auditCase{
		one("the default tenant", false, `{"name":"ci"}`),
		one("another tenant", true, `{"name":"ci"}`),
		one("with priority", false, `{"name":"ci","priority":{"class":"high","policy":"fixed"}}`),
	}
}

func apiKeyCases(suffix string, body func(*testing.T, *tokenRig, store.TenantID) string) []auditCase {
	one := func(where string, second bool) auditCase {
		c := auditCase{storage: where, request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			tenant := signInPlatformAccount(t, rig, second)
			claims, err := rig.signer.Verify(rig.session)
			if err != nil {
				t.Fatal(err)
			}
			full, err := rig.st.InTenant(tenant).CreateAPIKey(fixtureAudit(), "ci", claims.UserID)
			prepared(t, "", err)
			prefix := auth.PrefixOf(full)
			path := "/api/v1/apikeys/" + prefix + suffix
			obj := auditCaseObject{kind: "api_key", id: prefix, name: "ci", tenant: tenant}
			switch suffix {
			case "/name":
				obj.name = "updated"
				return path, `{"name":"updated"}`, obj
			case "/rotate":
				return path, "", obj
			case "/enable":
				in := rig.st.InTenant(tenant)
				prepared(t, "", in.RevokeAPIKey(fixtureAudit(), prefix))
				keys, err := in.UserAPIKeys(claims.UserID)
				prepared(t, "", err)
				b, err := json.Marshal(map[string]any{"revoked_at": keys[0].RevokedAt})
				prepared(t, "", err)
				return path, string(b), obj
			}
			return path, body(t, rig, tenant), obj
		}}
		if suffix == "/rotate" {
			tenant := store.DefaultTenantID
			if second {
				tenant = 2 // signInPlatformAccount creates the second tenant
			}
			c.also = []auditCaseObject{{kind: "api_key", name: "ci", tenant: tenant}}
			c.alsoIDs = func(t *testing.T, _ *store.Store, rec *httptest.ResponseRecorder) []string {
				return []string{createdAPIKeyPrefix(t, rec)}
			}
		}
		return c
	}
	return []auditCase{one("the default tenant", false), one("another tenant", true)}
}

// Creating an API key with an invalid priority creates no key and leaves one
// refused event; a valid priority leaves one ok event.
func TestCreateAPIKeyPriorityAudit(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"bad","priority":{"class":"platinum"}}`); answerCode(t, rec) != messages.ErrorPriorityClassInvalid {
		t.Fatalf("bad class = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"low","priority":{"class":"high","ceiling":"low","policy":"within_ceiling"}}`); answerCode(t, rec) != messages.ErrorPriorityClassInvalid {
		t.Fatalf("low ceiling = %d %s", rec.Code, rec.Body)
	}
	if keys, err := st.InTenant(store.DefaultTenantID).ListAPIKeys(); err != nil || len(keys) != 0 {
		t.Fatalf("keys after invalid priorities = %+v, %v", keys, err)
	}
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"good","priority":{"class":"high","policy":"fixed"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid priority = %d %s", rec.Code, rec.Body)
	}
	prefix := createdAPIKeyPrefix(t, rec)
	got := recorded(t, st, memory)
	if len(got) != 3 {
		t.Fatalf("events = %+v, want three", got)
	}
	// The ok event is appended immediately while refusals wait for the flush.
	if got[0].Action != auth.ActionAPIKeysManage.Name() || got[0].Result != auditlog.ResultOK || got[0].ObjectKind != "api_key" || got[0].ObjectID != prefix || got[0].ObjectName != "good" {
		t.Errorf("ok event = %+v", got[0])
	}
	for i := 1; i < 3; i++ {
		if got[i].Action != auth.ActionAPIKeysManage.Name() || got[i].Result != auditlog.ResultRefused || got[i].Code != messages.ErrorPriorityClassInvalid || got[i].ObjectID != "" {
			t.Errorf("refused event %d = %+v", i, got[i])
		}
	}
}

// Repeating an API key's scope, priority or revocation leaves no event and
// counts nothing as unreported.
func TestCredentialChangesThatChangeNothing(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	dep := &store.Deployment{TenantID: store.DefaultTenantID, Name: "d", ServedName: "d", Engine: "vllm", State: store.DeployActive}
	if err := st.DB().Create(dep).Error; err != nil {
		t.Fatal(err)
	}
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"k"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	prefix := createdAPIKeyPrefix(t, rec)
	var want []auditlog.Event
	want = append(want, auditlog.Event{Action: auth.ActionAPIKeysManage.Name(), ObjectID: prefix})
	for _, w := range []struct{ method, path, body, action string }{
		{http.MethodPut, "/name", `{"name":" k "}`, ""},
		{http.MethodPost, "/enable", `{"revoked_at":"2026-12-01T00:00:00Z"}`, ""},
		{http.MethodPut, "/scope", `{"all_deployments":true}`, ""},
		{http.MethodPut, "/scope", fmt.Sprintf(`{"all_deployments":false,"deployment_ids":[%d]}`, dep.ID), auth.ActionAPIKeysManage.Name()},
		{http.MethodPut, "/scope", fmt.Sprintf(`{"all_deployments":false,"deployment_ids":[%d,%d]}`, dep.ID, dep.ID), ""},
		{http.MethodPut, "/priority", `{"class":"","policy":"within_ceiling"}`, ""},
		{http.MethodPut, "/priority", `{"class":"high","policy":"fixed"}`, auth.ActionPriorityClassesAssign.Name()},
		{http.MethodPut, "/priority", `{"class":"high","policy":"fixed"}`, ""},
		{http.MethodDelete, "", "", auth.ActionAPIKeysManage.Name()},
		{http.MethodDelete, "", "", ""},
	} {
		if rec := rig.do(rig.session, w.method, "/api/v1/apikeys/"+prefix+w.path, w.body); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", w.method, w.path, rec.Code, rec.Body)
		}
		if w.action != "" {
			want = append(want, auditlog.Event{Action: w.action, ObjectID: prefix})
		}
	}
	if c, _ := st.AuditCounters(); c.Unreported != 0 {
		t.Errorf("unreported = %d, want 0", c.Unreported)
	}
	got := recorded(t, st, memory)
	for i, e := range got {
		if e.Result != auditlog.ResultOK || e.ObjectKind != "api_key" || e.ObjectName != "k" {
			t.Errorf("event %d = %+v", i, e)
		}
		got[i] = auditlog.Event{Action: e.Action, ObjectID: e.ObjectID}
	}
	wantEvents(t, got, want)
}

// checkingStorage runs check inside Append before storing the events, so a test
// can observe the state of the server at the moment the failed event is written.
type checkingStorage struct {
	*auditlogtest.Memory
	mu    sync.Mutex
	check func([]auditlog.Event)
}

func (c *checkingStorage) Append(ctx context.Context, events []auditlog.Event) error {
	c.mu.Lock()
	fn := c.check
	c.mu.Unlock()
	if fn != nil {
		fn(events)
	}
	return c.Memory.Append(ctx, events)
}

// After an unknown commit of a token or key revocation, the credential cache is
// dropped before the failed CLUSTER_WRITE_OUTCOME_UNKNOWN event is appended.
func TestCredentialCacheDropsBeforeUnknownOutcomeIsAppended(t *testing.T) {
	t.Run("platform token", func(t *testing.T) {
		storage := &checkingStorage{Memory: &auditlogtest.Memory{}}
		st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true, AuditStorage: withoutFixtures{storage}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		rig := newTokenRigOn(t, st)
		full, row, err := st.InTenant(store.DefaultTenantID).CreatePlatformToken(fixtureAudit(), 1, "tok", store.PlatformTokenRead, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.VerifyPlatformToken(full); err != nil {
			t.Fatal(err)
		}
		var verifyErr error
		called := false
		storage.mu.Lock()
		storage.check = func(events []auditlog.Event) {
			if len(events) == 1 && events[0].Result == auditlog.ResultFailed && events[0].Code == messages.ErrorClusterWriteOutcomeUnknown {
				called = true
				_, _, verifyErr = st.VerifyPlatformToken(full)
			}
		}
		storage.mu.Unlock()
		loseCommitOf(t, st, "platform_tokens")
		if rec := rig.do(rig.session, http.MethodDelete, fmt.Sprintf("/api/v1/platform-tokens/%d", row.ID), ""); answerCode(t, rec) != messages.ErrorClusterWriteOutcomeUnknown {
			t.Fatalf("delete = %d %s", rec.Code, rec.Body)
		}
		if !called || !errors.Is(verifyErr, store.ErrInvalidPlatformToken) {
			t.Errorf("during Append: called=%v, verifyErr=%v, want ErrInvalidPlatformToken", called, verifyErr)
		}
	})

	t.Run("api key", func(t *testing.T) {
		storage := &checkingStorage{Memory: &auditlogtest.Memory{}}
		st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true, AuditStorage: withoutFixtures{storage}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		rig := newTokenRigOn(t, st)
		full, err := st.InTenant(store.DefaultTenantID).CreateAPIKey(fixtureAudit(), "k", 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ResolveAPIKey(full); err != nil {
			t.Fatal(err)
		}
		var resolveErr error
		called := false
		storage.mu.Lock()
		storage.check = func(events []auditlog.Event) {
			if len(events) == 1 && events[0].Result == auditlog.ResultFailed && events[0].Code == messages.ErrorClusterWriteOutcomeUnknown {
				called = true
				_, resolveErr = st.ResolveAPIKey(full)
			}
		}
		storage.mu.Unlock()
		loseCommitOf(t, st, "api_keys")
		if rec := rig.do(rig.session, http.MethodDelete, "/api/v1/apikeys/"+auth.PrefixOf(full), ""); answerCode(t, rec) != messages.ErrorClusterWriteOutcomeUnknown {
			t.Fatalf("delete = %d %s", rec.Code, rec.Body)
		}
		if !called || !errors.Is(resolveErr, store.ErrInvalidAPIKey) {
			t.Errorf("during Append: called=%v, resolveErr=%v, want ErrInvalidAPIKey", called, resolveErr)
		}
	})
}

// No column of any credential audit event holds the full API key, the full
// platform token, either stored hash, or the platform token's prefix.
func TestCredentialEventsHoldNoSecret(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := newTokenRigOn(t, st)

	tokRec := rig.do(rig.session, http.MethodPost, "/api/v1/platform-tokens", `{"name":"ci-token","scope":"read"}`)
	if tokRec.Code != http.StatusCreated {
		t.Fatalf("create token = %d %s", tokRec.Code, tokRec.Body)
	}
	var tokResp struct {
		Token string `json:"token"`
		Item  struct {
			ID     uint   `json:"id"`
			Prefix string `json:"prefix"`
		} `json:"item"`
	}
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil {
		t.Fatal(err)
	}
	var tokRow store.PlatformToken
	if err := st.DB().First(&tokRow, tokResp.Item.ID).Error; err != nil {
		t.Fatal(err)
	}
	if rec := rig.do(rig.session, http.MethodDelete, fmt.Sprintf("/api/v1/platform-tokens/%d", tokResp.Item.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete token = %d %s", rec.Code, rec.Body)
	}

	keyRec := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"ci-key","priority":{"class":"high","policy":"fixed"}}`)
	if keyRec.Code != http.StatusCreated {
		t.Fatalf("create key = %d %s", keyRec.Code, keyRec.Body)
	}
	var keyResp struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(keyRec.Body.Bytes(), &keyResp); err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(keyResp.Key)
	var keyRow store.APIKey
	if err := st.DB().Where("prefix = ?", prefix).First(&keyRow).Error; err != nil {
		t.Fatal(err)
	}
	// Pasting the whole API key into {prefix} is refused and must not store it.
	if rec := rig.do(rig.session, http.MethodDelete, "/api/v1/apikeys/"+keyResp.Key, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete pasted key = %d %s", rec.Code, rec.Body)
	}
	rotated := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys/"+prefix+"/rotate", "")
	var next struct {
		Key string `json:"key"`
	}
	if rotated.Code != http.StatusOK || json.Unmarshal(rotated.Body.Bytes(), &next) != nil || next.Key == "" {
		t.Fatal("expected the rotated credential")
	}
	var nextRow store.APIKey
	if err := st.DB().First(&nextRow, keyRow.ID).Error; err != nil {
		t.Fatal(err)
	}
	if nextRow.Prefix != auth.PrefixOf(next.Key) || nextRow.Hash == keyRow.Hash {
		t.Fatal("credential was not replaced")
	}
	prefix = nextRow.Prefix
	if rec := rig.do(rig.session, http.MethodDelete, "/api/v1/apikeys/"+prefix, ""); rec.Code != http.StatusOK {
		t.Fatalf("delete key = %d %s", rec.Code, rec.Body)
	}
	noSecretInEvents(t, st, 7, []string{
		next.Key, nextRow.Hash, store.HashToken(next.Key),
		tokResp.Token, tokRow.Hash, tokResp.Item.Prefix,
		keyResp.Key, keyRow.Hash, store.HashToken(keyResp.Key),
	})
}
