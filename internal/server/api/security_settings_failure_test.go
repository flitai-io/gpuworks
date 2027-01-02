package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// A transient SELECT failure must not look like a real restrictive policy.
// Writes remain available, reproducing the read-fails/write-succeeds path;
// the policy is checked through HTTP again after the one failed read.
func TestSecuritySettingsReadFailureDoesNotReplacePolicy(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			st, err := store.Open(memdb.DSN(t, ""), bus.New())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			signer, admin := roleTestToken(t, st, "admin")
			router := Router(Deps{Store: st, AuthSigner: signer, Server: StaticServerSettings{ContainerHostAccessAllow: true}})
			call := func(method, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, "/api/v1/security/settings", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+admin)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				return w
			}
			const originalPatch = `{"playground_preview_network":true,"inference_open_access":true,"container_host_access":true}`
			const originalResp = `{"playground_preview_network":true,"inference_open_access":true,"container_host_access":true,"allow_container_host_access":true,"webterm_max_mode":"host","console_upgrade":"signed_only","high_risk_action_verification_mode":"off","high_risk_action_verification_modes":["off","password","totp","password_and_totp"],"webterm_guard_mode":"enforce","webterm_guard_modes":["enforce"],"webterm_guard_auth_mode":"auto","webterm_guard_auth_modes":["auto","password","totp","password_and_totp"],"require_mfa_for_privileged":false}`
			if w := call(http.MethodPatch, originalPatch); w.Code != http.StatusOK {
				t.Fatalf("initial policy: %d %s", w.Code, w.Body)
			}
			failedReads := 0
			const hook = "test:transient-security-read"
			if err := st.DB().Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if tx.Statement.Table == "settings" && failedReads == 0 {
					failedReads++
					tx.AddError(errors.New("private storage read failure details"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.DB().Callback().Query().Remove(hook) })
			w := call(method, `{"playground_preview_network":false}`)
			if w.Code != http.StatusInternalServerError || strings.TrimSpace(w.Body.String()) != `{"code":"SECURITY_SETTINGS_UNAVAILABLE","error":"security settings could not be read; retry or inspect the server log"}` {
				t.Errorf("failed read must be an unavailable response, not a policy: %d %s", w.Code, w.Body)
			}
			if failedReads != 1 {
				t.Fatalf("fixture failed %d reads, want exactly one", failedReads)
			}
			w = call(http.MethodGet, "")
			if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != originalResp {
				t.Errorf("a failed policy read changed the saved switches: %d %s", w.Code, w.Body)
			}
		})
	}
}
