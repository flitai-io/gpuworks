package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// Whoever holds an administrator's session can change the stored settings, so
// the floors of server.yaml decide whatever the database says.
func TestSecuritySettingsKeepToServerConfigFloors(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", testPassword); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("security-floors-test-signing-key", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	type caller func(method, path, body string) *httptest.ResponseRecorder
	serve := func(server StaticServerSettings) caller {
		t.Helper()
		router := Router(Deps{Store: st, AuthSigner: signer, Server: server})
		login := httptest.NewRecorder()
		router.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"`+testPassword+`"}`)))
		if login.Code != http.StatusOK {
			t.Fatalf("login = %d %s", login.Code, login.Body)
		}
		return func(method, path, body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			for _, c := range login.Result().Cookies() {
				req.AddCookie(c)
			}
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}
	}
	const path = "/api/v1/security/settings"
	type settings struct {
		Guard             string   `json:"webterm_guard_mode"`
		Guards            []string `json:"webterm_guard_modes"`
		Verification      string   `json:"high_risk_action_verification_mode"`
		VerificationModes []string `json:"high_risk_action_verification_modes"`
		GuardAuths        []string `json:"webterm_guard_auth_modes"`
	}
	read := func(call caller) (got settings) {
		t.Helper()
		rec := call(http.MethodGet, path, "")
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("read = %d %s", rec.Code, rec.Body)
		}
		return got
	}
	refused := func(rec *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if rec.Code != status || !strings.Contains(rec.Body.String(), `"`+code+`"`) {
			t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body, status, code)
		}
	}

	t.Run("the command guard cannot be loosened by default", func(t *testing.T) {
		call := serve(StaticServerSettings{})
		for _, mode := range []string{"observe", "off"} {
			rec := call(http.MethodPatch, path, `{"webterm_guard_mode":"`+mode+`"}`)
			refused(rec, http.StatusForbidden, messages.ErrorSecuritySettingLockedByServerConfig)
			if !strings.Contains(rec.Body.String(), `"config_key":"webterm_guard_min_mode"`) {
				t.Fatalf("the refusal does not name the key: %s", rec.Body)
			}
		}
		if got := read(call); got.Guard != "enforce" || !slices.Equal(got.Guards, []string{"enforce"}) {
			t.Fatalf("settings = %+v", got)
		}
	})

	t.Run("observe as the floor leaves off out of reach", func(t *testing.T) {
		call := serve(StaticServerSettings{GuardMinMode: "observe"})
		refused(call(http.MethodPatch, path, `{"webterm_guard_mode":"off"}`), http.StatusForbidden, messages.ErrorSecuritySettingLockedByServerConfig)
		if rec := call(http.MethodPatch, path, `{"webterm_guard_mode":"observe"}`); rec.Code != http.StatusOK {
			t.Fatalf("observe = %d %s", rec.Code, rec.Body)
		}
		// The same database under the default floor enforces again.
		if got := read(serve(StaticServerSettings{})); got.Guard != "enforce" {
			t.Fatalf("a stored observe is in effect below the floor: %+v", got)
		}
	})

	t.Run("the verification floor asks whatever is stored", func(t *testing.T) {
		if err := st.SetSecurityPolicy(store.SecurityPolicy{}); err != nil {
			t.Fatal(err)
		}
		call := serve(StaticServerSettings{VerificationMinMode: "password"})
		if got := read(call); got.Verification != "password" || !slices.Equal(got.VerificationModes, []string{"password", "password_and_totp"}) {
			t.Fatalf("settings = %+v", got)
		}
		for _, mode := range []string{"off", "totp"} {
			refused(call(http.MethodPatch, path, `{"high_risk_action_verification_mode":"`+mode+`"}`), http.StatusForbidden, messages.ErrorSecuritySettingLockedByServerConfig)
		}
		const loosen = `{"inference_open_access":true}`
		refused(call(http.MethodPatch, path, loosen), http.StatusForbidden, messages.ErrorStepUpRequired)
		if rec := call(http.MethodPost, "/api/v1/auth/step-up", `{"password":"`+testPassword+`"}`); rec.Code != http.StatusOK {
			t.Fatalf("verify = %d %s", rec.Code, rec.Body)
		}
		if rec := call(http.MethodPatch, path, loosen); rec.Code != http.StatusOK {
			t.Fatalf("after verification = %d %s", rec.Code, rec.Body)
		}
		// Saving another setting does not store the floor as the administrator's choice.
		if stored, err := st.ReadSecurityPolicy(); err != nil || stored.HighRiskActionVerificationMode != "" {
			t.Fatalf("stored policy = %+v, %v", stored, err)
		}
	})

	t.Run("a floor with totp names what the account has to do", func(t *testing.T) {
		call := serve(StaticServerSettings{VerificationMinMode: "totp"})
		refused(call(http.MethodPatch, path, `{"playground_preview_network":true}`), http.StatusForbidden, messages.ErrorStepUpMFANotEnrolled)
		if got := read(call); !slices.Equal(got.GuardAuths, []string{"auto", "totp", "password_and_totp"}) {
			t.Fatalf("settings = %+v", got)
		}
		refused(call(http.MethodPatch, path, `{"webterm_guard_auth_mode":"password"}`), http.StatusForbidden, messages.ErrorSecuritySettingLockedByServerConfig)
	})

	t.Run("the former name is refused, not ignored", func(t *testing.T) {
		refused(serve(StaticServerSettings{})(http.MethodPatch, path, `{"step_up_mode":"password"}`), http.StatusBadRequest, messages.ErrorSecuritySettingRenamed)
	})
}
