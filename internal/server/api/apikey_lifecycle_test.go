package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestAPIKeyLifecycleWire(t *testing.T) {
	rig := newKeysTenantRig(t)
	prefix, old := rig.createKey(t, rig.worker, `{"name":"app"}`)
	path := "/api/v1/apikeys/" + prefix
	request := func(user, method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		rec := rig.do(user, method, path, body)
		if rec.Code != status {
			t.Fatalf("%s %s = %d, want %d", method, path, rec.Code, status)
		}
		return rec
	}
	read := func(user string) dto.APIKey {
		t.Helper()
		rec := request(user, http.MethodGet, "/api/v1/apikeys", "", 200)
		var result struct {
			Items []dto.APIKey `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || len(result.Items) != 1 {
			t.Fatalf("list: %v", err)
		}
		return result.Items[0]
	}
	for _, suffix := range []string{"/name", "/enable", "/rotate"} {
		request(rig.worker, http.MethodGet, path+suffix, "", http.StatusMethodNotAllowed)
	}
	original := read(rig.worker)
	if original.SecretVersion != 1 || !original.CanRotate || original.CanEnable || read(rig.boss).CanRotate {
		t.Fatal("rotation should be offered only to the owner")
	}
	for _, user := range []string{rig.member, rig.session} {
		request(user, http.MethodPut, path+"/name", `{"name":"changed"}`, 404)
		request(user, http.MethodPost, path+"/rotate", "", 404)
		request(user, http.MethodPost, path+"/enable", `{"revoked_at":"2026-10-01T01:00:00Z"}`, 404)
	}
	request(rig.boss, http.MethodPost, path+"/rotate", "", 404)
	other := tenantSession(t, rig.tokenRig, store.DefaultTenantID, "second-owner", "user")
	unowned, err := rig.st.InTenant(store.DefaultTenantID).CreateAPIKey(fixtureAudit(), "legacy", 0)
	if err != nil {
		t.Fatal(err)
	}
	request(rig.session, http.MethodPost, "/api/v1/apikeys/"+auth.PrefixOf(unowned)+"/rotate", "", 404)
	mine, _ := rig.createKey(t, rig.member, `{"name":"mine"}`)
	for _, op := range []struct{ method, suffix, body string }{{"POST", "/rotate", ""}, {"POST", "/enable", `{"revoked_at":"2026-10-01T01:00:00Z"}`}, {"PUT", "/name", `{"name":"other"}`}} {
		request(other, op.method, "/api/v1/apikeys/"+mine+op.suffix, op.body, 404)
	}
	for _, name := range []string{" ", "", strings.Repeat("x", 257)} {
		request(rig.worker, http.MethodPut, path+"/name", `{"name":"`+name+`"}`, 400)
	}
	request(rig.worker, http.MethodPost, path+"/rotate", `{"user_id":1}`, 400)
	request(rig.worker, http.MethodPost, path+"/enable", `{}`, 400)
	request(rig.worker, http.MethodDelete, path, "", 200)
	request(rig.worker, http.MethodPost, path+"/rotate", "", 409)
	rename := request(rig.worker, http.MethodPut, path+"/name", `{"name":"  renamed  "}`, 200)
	revoked := read(rig.worker)
	if revoked.SecretVersion != 1 || revoked.Name != "renamed" || !revoked.CanEnable || revoked.CanRotate || revoked.Revoked == nil || revoked.ID != original.ID {
		t.Fatal("revoked key metadata")
	}
	if _, err := rig.st.ResolveAPIKey(old); !errors.Is(err, store.ErrInvalidAPIKey) {
		t.Fatal("renaming reactivated key")
	}
	body := func(key dto.APIKey) string {
		b, err := json.Marshal(map[string]any{"revoked_at": key.Revoked})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	enabled := request(rig.worker, http.MethodPost, path+"/enable", body(revoked), 200)
	request(rig.worker, http.MethodPost, path+"/enable", body(revoked), 200)
	for _, rec := range []*httptest.ResponseRecorder{rename, enabled} {
		if strings.Contains(rec.Body.String(), old) || strings.Contains(rec.Body.String(), `"hash"`) || strings.Contains(rec.Body.String(), `"key"`) {
			t.Fatal("credential in metadata response")
		}
	}
	if _, err := rig.st.ResolveAPIKey(old); err != nil {
		t.Fatal(err)
	}
	request(rig.worker, http.MethodDelete, path, "", 200)
	request(rig.worker, http.MethodPost, path+"/enable", body(revoked), 409)
	request(rig.worker, http.MethodPost, path+"/enable", body(read(rig.worker)), 200)
	rotate := request(rig.worker, http.MethodPost, path+"/rotate", "", 200)
	var result dto.RotatedAPIKey
	if err := json.Unmarshal(rotate.Body.Bytes(), &result); err != nil || result.ID != original.ID || result.Prefix == prefix || result.Prefix != auth.PrefixOf(result.Key) || rotate.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("rotation response contract")
	}
	if _, err := rig.st.ResolveAPIKey(old); !errors.Is(err, store.ErrInvalidAPIKey) {
		t.Fatal("old credential still valid")
	}
	for _, op := range []struct{ method, suffix, body string }{{"POST", "/rotate", ""}, {"POST", "/enable", body(revoked)}, {"PUT", "/name", `{"name":"stale"}`}, {"DELETE", "", ""}, {"PUT", "/scope", `{"all_deployments":true}`}} {
		request(rig.worker, op.method, path+op.suffix, op.body, 404)
	}
	path = "/api/v1/apikeys/" + result.Prefix
	request(rig.boss, http.MethodDelete, path, "", 200)
	adminRevoked := read(rig.worker)
	if adminRevoked.SecretVersion != 2 || adminRevoked.CanEnable || !read(rig.boss).CanEnable {
		t.Fatal("administrative revocation exposed to owner")
	}
	request(rig.worker, http.MethodPost, path+"/enable", body(adminRevoked), 404)
	request(rig.boss, http.MethodPost, path+"/enable", body(adminRevoked), 200)
	if identity, err := rig.st.ResolveAPIKey(result.Key); err != nil || identity.KeyID != original.ID {
		t.Fatalf("rotated credential: %v", err)
	}
	if _, err := rig.st.ResolveAPIKey(old); !errors.Is(err, store.ErrInvalidAPIKey) {
		t.Fatal("enable restored retired value")
	}
}

func TestAPIKeyRotateUnknownContentLength(t *testing.T) {
	rig := newKeysTenantRig(t)
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"empty", "", http.StatusOK},
		{"object", strings.Repeat(" ", 1100) + "{}", http.StatusOK},
		{"unknown field", `{"user_id":1}`, http.StatusBadRequest},
		{"too large", strings.Repeat(" ", defaultJSONBodyLimit) + "{}", http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix, old := rig.createKey(t, rig.worker, `{"name":"client"}`)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/apikeys/"+prefix+"/rotate", strings.NewReader(tc.body))
			req.ContentLength = -1
			req.Header.Set("Authorization", "Bearer "+rig.worker)
			rec := httptest.NewRecorder()
			rig.h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			if tc.want != http.StatusOK {
				if _, err := rig.st.ResolveAPIKey(old); err != nil {
					t.Fatalf("rejected body invalidated key: %v", err)
				}
				return
			}
			var wire map[string]json.RawMessage
			if json.Unmarshal(rec.Body.Bytes(), &wire) != nil || len(wire) != 3 || wire["id"] == nil || wire["prefix"] == nil || wire["key"] == nil || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("unexpected rotation response")
			}
		})
	}
}

func TestAPIKeyAssistantReadOmitsWriteActions(t *testing.T) {
	rig := newKeysTenantRig(t)
	prefix, _ := rig.createKey(t, rig.worker, `{"name":"revoked"}`)
	if rec := rig.do(rig.worker, http.MethodDelete, "/api/v1/apikeys/"+prefix, ""); rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d", rec.Code)
	}
	rig.createKey(t, rig.worker, `{"name":"active"}`)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/apikeys", nil)
	req.Header.Set("Authorization", "Bearer "+rig.worker)
	req = req.WithContext(context.WithValue(req.Context(), assistantReadKey{}, true))
	rec := httptest.NewRecorder()
	rig.h.ServeHTTP(rec, req)
	var list struct{ Items []dto.APIKey }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 2 {
		t.Fatalf("list keys: %d", rec.Code)
	}
	for _, k := range list.Items {
		if k.CanEnable || k.CanRotate {
			t.Fatal("assistant read offered a write")
		}
	}
}

func TestAPIKeyWriteReturnsOnlyTheChangedKey(t *testing.T) {
	rig := newKeysTenantRig(t)
	prefix, _ := rig.createKey(t, rig.worker, fmt.Sprintf(`{"name":"app","deployment_ids":[%d]}`, rig.theirs))
	rig.createKey(t, rig.worker, `{"name":"other"}`)
	path := "/api/v1/apikeys/" + prefix
	for _, caller := range []string{rig.worker, rig.boss} {
		rec := rig.do(caller, http.MethodPut, path+"/name", `{"name":"renamed"}`)
		var k dto.APIKey
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &k) != nil || k.Prefix != prefix || k.Name != "renamed" ||
			k.CanRotate != (caller == rig.worker) || k.AllDeployments || len(k.Deployments) != 1 || k.Deployments[0].ID != rig.theirs {
			t.Fatalf("wrong key, permissions or grants after rename: %d", rec.Code)
		}
	}
}
