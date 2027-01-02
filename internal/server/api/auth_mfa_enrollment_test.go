package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestMFARecoveryCodesOnTheWire(t *testing.T) {
	rig := newMFARig(t)
	const passwordOnly = `{"username":"admin","password":"` + testPassword + `"}`
	cookie := mfaSessionCookie(t, rig.login(passwordOnly))

	rec := rig.do(http.MethodPost, "/api/v1/auth/mfa/totp/enrollment", cookie, "")
	var enroll struct{ Secret, Token string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &enroll) != nil {
		t.Fatalf("enrollment = %d %s", rec.Code, rec.Body)
	}
	enableRaw, _ := json.Marshal(map[string]string{"token": enroll.Token, "code": rig.code(t, enroll.Secret, -1), "current_password": testPassword})
	enableRec := rig.do(http.MethodPost, "/api/v1/auth/mfa/totp", cookie, string(enableRaw))
	var enableResp struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if enableRec.Code != http.StatusOK || json.Unmarshal(enableRec.Body.Bytes(), &enableResp) != nil || len(enableResp.RecoveryCodes) != mfa.RecoveryCodeCount {
		t.Fatalf("enable = %d %s", enableRec.Code, enableRec.Body)
	}

	// Sign in using the first recovery code (lowercase, no dash); must work once and reject replay.
	start := func() string {
		t.Helper()
		r := rig.login(passwordOnly)
		var step map[string]any
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &step) != nil || step["next_step"] != "mfa" {
			t.Fatalf("login = %d %s", r.Code, r.Body)
		}
		return step["ticket"].(string)
	}
	firstCode := enableResp.RecoveryCodes[0]
	ticket := start()
	body, _ := json.Marshal(map[string]string{
		"ticket": ticket,
		"method": string(mfa.MethodRecoveryCode),
		"code":   strings.ToLower(strings.ReplaceAll(firstCode, "-", "")),
	})
	signedIn := rig.do(http.MethodPost, "/api/v1/auth/login/mfa", nil, string(body))
	if signedIn.Code != http.StatusOK {
		t.Fatalf("recovery code login = %d %s", signedIn.Code, signedIn.Body)
	}
	session := mfaSessionCookie(t, signedIn)

	// Replaying the same recovery code on a new sign-in ticket must fail.
	ticket2 := start()
	replayBody, _ := json.Marshal(map[string]string{"ticket": ticket2, "method": string(mfa.MethodRecoveryCode), "code": firstCode})
	wantAnswer(t, "replayed recovery code", rig.do(http.MethodPost, "/api/v1/auth/login/mfa", nil, string(replayBody)),
		http.StatusUnauthorized, `{"code":"MFA_CODE_INVALID","error":"the second factor code is wrong","params":{"method":"recovery_code"}}`)

	// Status reports 9 remaining codes and never echoes plaintext recovery codes.
	statusRec := rig.do(http.MethodGet, "/api/v1/auth/mfa", session, "")
	if statusRec.Code != http.StatusOK || strings.Contains(statusRec.Body.String(), "recovery_codes") || !strings.Contains(statusRec.Body.String(), `"remaining_codes":9`) {
		t.Fatalf("status after 1 recovery code = %d %s", statusRec.Code, statusRec.Body)
	}

	// Removing recovery_code directly is refused.
	rmBody, _ := json.Marshal(map[string]string{"code": enableResp.RecoveryCodes[1], "current_password": testPassword})
	wantAnswer(t, "remove recovery_code directly", rig.do(http.MethodPost, "/api/v1/auth/mfa/recovery_code/remove", session, string(rmBody)),
		http.StatusConflict, `{"code":"MFA_METHOD_NOT_REMOVABLE","error":"recovery codes are managed with your authenticator app and cannot be removed on their own","params":{"method":"recovery_code"}}`)

	// Regenerating recovery codes requires a valid current TOTP code and replaces old codes.
	regenBody, _ := json.Marshal(map[string]string{"code": rig.code(t, enroll.Secret, 0), "current_password": testPassword})
	regenRec := rig.do(http.MethodPost, "/api/v1/auth/mfa/recovery-codes/regenerate", session, string(regenBody))
	var regenResp struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if regenRec.Code != http.StatusOK || json.Unmarshal(regenRec.Body.Bytes(), &regenResp) != nil || len(regenResp.RecoveryCodes) != mfa.RecoveryCodeCount {
		t.Fatalf("regenerate = %d %s", regenRec.Code, regenRec.Body)
	}
	// Old unused code is now invalid; new code works.
	ticket3 := start()
	oldBody, _ := json.Marshal(map[string]string{"ticket": ticket3, "method": string(mfa.MethodRecoveryCode), "code": enableResp.RecoveryCodes[1]})
	wantAnswer(t, "old code after regenerate", rig.do(http.MethodPost, "/api/v1/auth/login/mfa", nil, string(oldBody)),
		http.StatusUnauthorized, `{"code":"MFA_CODE_INVALID","error":"the second factor code is wrong","params":{"method":"recovery_code"}}`)
	newBody, _ := json.Marshal(map[string]string{"ticket": ticket3, "method": string(mfa.MethodRecoveryCode), "code": regenResp.RecoveryCodes[0]})
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa", nil, string(newBody)); rec.Code != http.StatusOK {
		t.Fatalf("fresh recovery code = %d %s", rec.Code, rec.Body)
	}

	// Ensure no plaintext recovery code ever appears in any DB table.
	var storedCodes []store.MFARecoveryCode
	if err := rig.st.DB().Find(&storedCodes).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range storedCodes {
		for _, c := range append(enableResp.RecoveryCodes, regenResp.RecoveryCodes...) {
			if strings.Contains(row.CodeHash, c) || strings.Contains(row.CodeHash, mfa.NormalizeRecoveryCode(c)) {
				t.Fatalf("plaintext recovery code leaked in mfa_recovery_codes: %+v", row)
			}
		}
	}
}

func TestMandatoryMFAForPrivilegedAccountsForcedEnrollmentAndRecovery(t *testing.T) {
	rig := newMFARig(t)
	tenant := rig.st.InTenant(store.DefaultTenantID)

	// Create a second platform admin (unenrolled), a regular default-tenant member, and a non-default tenant admin.
	opsHash, err := auth.HashPassword("opsadmin-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.User{
		TenantID:     store.DefaultTenantID,
		Username:     "opsadmin",
		Role:         "admin",
		PasswordHash: opsHash,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.CreateLocalUser(store.SystemAudit(store.AuditSourceSeed, fixtureAction), "member1", "", "member1-password-2026"); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, fixtureAction), store.NewTenant{
		Slug:  "acme",
		Name:  "Acme",
		Admin: &store.NewTenantAdmin{Username: "acmeadmin", Password: "acmeadmin-password-2026"},
	}, func() *store.TenantLimit { return nil }); err != nil {
		t.Fatal(err)
	}

	adminCookie := mfaSessionCookie(t, rig.login(`{"username":"admin","password":"`+testPassword+`"}`))

	// Enabling require_mfa_for_privileged before the calling admin has TOTP enrolled is refused.
	if rec := rig.do(http.MethodPatch, "/api/v1/security/settings", adminCookie, `{"require_mfa_for_privileged":true}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "STEP_UP_MFA_NOT_ENROLLED") {
		t.Fatalf("enable require_mfa_for_privileged without caller TOTP = %d %s", rec.Code, rec.Body)
	}

	// Enroll TOTP on admin, then enable require_mfa_for_privileged.
	e, err := tenant.BeginTOTPEnrollment(1, rig.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.EnableTOTP(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), 1, e.Token, rig.code(t, e.Secret, -1), rig.now); err != nil {
		t.Fatal(err)
	}
	patchRec := rig.do(http.MethodPatch, "/api/v1/security/settings", adminCookie, `{"require_mfa_for_privileged":true}`)
	if patchRec.Code != http.StatusOK || !strings.Contains(patchRec.Body.String(), `"require_mfa_for_privileged":true`) {
		t.Fatalf("enable require_mfa_for_privileged = %d %s", patchRec.Code, patchRec.Body)
	}

	// Admin cannot remove their last primary factor while policy is active.
	statusRec := rig.do(http.MethodGet, "/api/v1/auth/mfa", adminCookie, "")
	if statusRec.Code != http.StatusOK || !strings.Contains(statusRec.Body.String(), `"required_by_policy":true`) || !strings.Contains(statusRec.Body.String(), `"can_remove":false`) {
		t.Fatalf("admin status under policy = %d %s", statusRec.Code, statusRec.Body)
	}
	rmBody, _ := json.Marshal(map[string]string{"code": rig.code(t, e.Secret, 0), "current_password": testPassword})
	wantAnswer(t, "remove TOTP under mandatory policy", rig.do(http.MethodPost, "/api/v1/auth/mfa/totp/remove", adminCookie, string(rmBody)),
		http.StatusConflict, `{"code":"MFA_REQUIRED_BY_POLICY","error":"the platform security policy requires a second factor on this account","params":{"method":"totp"}}`)

	// Regular member and non-default tenant admin (ADR 0136: no nodes.terminal / nodes.access) still sign in directly.
	if rec := rig.login(`{"username":"member1","password":"member1-password-2026"}`); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "next_step") {
		t.Fatalf("member1 login under policy = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.login(`{"username":"acmeadmin","password":"acmeadmin-password-2026","tenant":"acme"}`); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "next_step") {
		t.Fatalf("acmeadmin login under policy = %d %s", rec.Code, rec.Body)
	}

	// Unenrolled platform admin (opsadmin) gets next_step: "mfa_enroll" with NO session cookie.
	stepRec := rig.login(`{"username":"opsadmin","password":"opsadmin-password-2026"}`)
	var step map[string]any
	if stepRec.Code != http.StatusOK || json.Unmarshal(stepRec.Body.Bytes(), &step) != nil || step["next_step"] != "mfa_enroll" || fmt.Sprint(step["methods"]) != "[totp]" {
		t.Fatalf("opsadmin login under policy = %d %s", stepRec.Code, stepRec.Body)
	}
	for _, c := range stepRec.Result().Cookies() {
		if c.Name == managementCookie && c.Value != "" {
			t.Fatal("forced enrollment step must not set a session cookie")
		}
	}
	enrollTicket := step["ticket"].(string)

	// Cannot bypass forced enrollment by sending enrollTicket to /auth/login/mfa.
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa", nil, `{"ticket":"`+enrollTicket+`","method":"totp","code":"123456"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("enroll ticket on /auth/login/mfa = %d %s, want 401", rec.Code, rec.Body)
	}

	// Start forced TOTP enrollment with ticket.
	startRec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp/enrollment", nil, `{"ticket":"`+enrollTicket+`"}`)
	var setup struct{ Secret, Token string }
	if startRec.Code != http.StatusOK || json.Unmarshal(startRec.Body.Bytes(), &setup) != nil || setup.Secret == "" || setup.Token == "" {
		t.Fatalf("forced enroll start = %d %s", startRec.Code, startRec.Body)
	}

	// Wrong code returns 400 MFA_CODE_INVALID and sets no cookie.
	badConfirm, _ := json.Marshal(map[string]string{"ticket": enrollTicket, "token": setup.Token, "code": "000000"})
	wantAnswer(t, "forced enroll wrong code", rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp", nil, string(badConfirm)),
		http.StatusBadRequest, `{"code":"MFA_CODE_INVALID","error":"the second factor code is wrong","params":{"method":"totp"}}`)

	// Valid code completes enrollment, returns session + recovery_codes, and consumes the ticket.
	okConfirm, _ := json.Marshal(map[string]string{"ticket": enrollTicket, "token": setup.Token, "code": rig.code(t, setup.Secret, 0)})
	confirmRec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp", nil, string(okConfirm))
	var confirmResp struct {
		Token         string   `json:"token"`
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if confirmRec.Code != http.StatusOK || json.Unmarshal(confirmRec.Body.Bytes(), &confirmResp) != nil || confirmResp.Token == "" || len(confirmResp.RecoveryCodes) != mfa.RecoveryCodeCount {
		t.Fatalf("forced enroll confirm = %d %s", confirmRec.Code, confirmRec.Body)
	}
	opsCookie := mfaSessionCookie(t, confirmRec)
	if rec := rig.do(http.MethodGet, "/api/v1/auth/me", opsCookie, ""); rec.Code != http.StatusOK {
		t.Fatalf("opsadmin /auth/me after forced enrollment = %d %s", rec.Code, rec.Body)
	}
	// Reusing the enrollment ticket is rejected.
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp", nil, string(okConfirm)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused enroll ticket = %d %s, want 401", rec.Code, rec.Body)
	}

	// Out-of-band RecoverUserPassword (reset-password) while policy is ON clears admin's MFA and lets admin re-enroll cleanly on next login.
	if err := rig.st.RecoverUserPassword(store.SystemAudit(store.AuditSourceResetPassword, auth.AuditPassword), "admin", "recovered-admin-password-2026"); err != nil {
		t.Fatal(err)
	}
	recoveredStep := rig.login(`{"username":"admin","password":"recovered-admin-password-2026"}`)
	var recStep map[string]any
	if recoveredStep.Code != http.StatusOK || json.Unmarshal(recoveredStep.Body.Bytes(), &recStep) != nil || recStep["next_step"] != "mfa_enroll" {
		t.Fatalf("admin login after reset-password under mandatory MFA = %d %s, want mfa_enroll", recoveredStep.Code, recoveredStep.Body)
	}
}

func TestMFARecoveryRegenerateNegativeAndForcedEnrollmentGuards(t *testing.T) {
	rig := newMFARig(t)
	tenant := rig.st.InTenant(store.DefaultTenantID)
	adminCookie := mfaSessionCookie(t, rig.login(`{"username":"admin","password":"`+testPassword+`"}`))

	// 1. Regenerating recovery codes before TOTP is enrolled returns 409 MFA_NOT_ENROLLED.
	unenrolledBody, _ := json.Marshal(map[string]string{"code": "123456", "current_password": testPassword})
	wantAnswer(t, "regenerate before enroll", rig.do(http.MethodPost, "/api/v1/auth/mfa/recovery-codes/regenerate", adminCookie, string(unenrolledBody)),
		http.StatusConflict, `{"code":"MFA_NOT_ENROLLED","error":"the account has no second factor of this method","params":{"method":"totp"}}`)

	// Enroll TOTP on admin.
	e, err := tenant.BeginTOTPEnrollment(1, rig.now)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := tenant.EnableTOTP(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), 1, e.Token, rig.code(t, e.Secret, -1), rig.now)
	if err != nil {
		t.Fatal(err)
	}
	// 2. Submitting a recovery code (instead of TOTP) to regenerate is rejected.
	recCodeBody, _ := json.Marshal(map[string]string{"code": codes[0], "current_password": testPassword})
	wantAnswer(t, "regenerate with recovery code", rig.do(http.MethodPost, "/api/v1/auth/mfa/recovery-codes/regenerate", adminCookie, string(recCodeBody)),
		http.StatusBadRequest, `{"code":"MFA_CODE_INVALID","error":"the second factor code is wrong","params":{"method":"totp"}}`)
	// 3. Wrong current password is rejected.
	badPwBody, _ := json.Marshal(map[string]string{"code": rig.code(t, e.Secret, 0), "current_password": "wrong-password"})
	wantAnswer(t, "regenerate with wrong password", rig.do(http.MethodPost, "/api/v1/auth/mfa/recovery-codes/regenerate", adminCookie, string(badPwBody)),
		http.StatusBadRequest, `{"code":"CURRENT_PASSWORD_INVALID","error":"the current password is wrong"}`)

	// 4. Disabling require_mfa_for_privileged is guarded by high_risk_action_verification_mode (both interactive session and write platform token).
	if rec := rig.do(http.MethodPatch, "/api/v1/security/settings", adminCookie, `{"require_mfa_for_privileged":true,"high_risk_action_verification_mode":"password"}`); rec.Code != http.StatusOK {
		t.Fatalf("enable mandatory MFA + high_risk_action_verification_mode = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(http.MethodPatch, "/api/v1/security/settings", adminCookie, `{"require_mfa_for_privileged":false}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "STEP_UP_REQUIRED") {
		t.Fatalf("disable require_mfa_for_privileged without step-up = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body)
	}
	// Step-up satisfies the loosening guard.
	if rec := rig.do(http.MethodPost, "/api/v1/auth/step-up", adminCookie, `{"password":"`+testPassword+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("step-up = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(http.MethodPatch, "/api/v1/security/settings", adminCookie, `{"require_mfa_for_privileged":false}`); rec.Code != http.StatusOK {
		t.Fatalf("disable require_mfa_for_privileged after step-up = %d %s", rec.Code, rec.Body)
	}
	// Re-enable mandatory MFA for the cross-tenant and disabled-account forced-enrollment checks.
	if rec := rig.do(http.MethodPatch, "/api/v1/security/settings", adminCookie, `{"require_mfa_for_privileged":true}`); rec.Code != http.StatusOK {
		t.Fatalf("re-enable mandatory MFA = %d %s", rec.Code, rec.Body)
	}

	// 5. Cross-tenant ticket isolation and disabled-account refusal on forced enrollment routes.
	if _, err := rig.st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, fixtureAction), store.NewTenant{
		Slug:  "other",
		Name:  "Other",
		Admin: &store.NewTenantAdmin{Username: "otheradmin", Password: "otheradmin-password-2026"},
	}, func() *store.TenantLimit { return nil }); err != nil {
		t.Fatal(err)
	}
	opsHash, err := auth.HashPassword("ops2-password-2026")
	if err != nil {
		t.Fatal(err)
	}
	ops2 := store.User{TenantID: store.DefaultTenantID, Username: "ops2", Role: "admin", PasswordHash: opsHash}
	if err := rig.st.DB().Create(&ops2).Error; err != nil {
		t.Fatal(err)
	}
	stepRec := rig.login(`{"username":"ops2","password":"ops2-password-2026"}`)
	var step struct{ Ticket string }
	if stepRec.Code != http.StatusOK || json.Unmarshal(stepRec.Body.Bytes(), &step) != nil || step.Ticket == "" {
		t.Fatalf("ops2 login = %d %s", stepRec.Code, stepRec.Body)
	}
	// Cross-tenant start & confirm must be refused with 401 MFA_CHALLENGE_INVALID.
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp/enrollment", nil, `{"ticket":"`+step.Ticket+`","tenant":"other"}`); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "MFA_CHALLENGE_INVALID") {
		t.Fatalf("cross-tenant enroll start = %d %s", rec.Code, rec.Body)
	}
	startRec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp/enrollment", nil, `{"ticket":"`+step.Ticket+`"}`)
	var setup struct{ Secret, Token string }
	if startRec.Code != http.StatusOK || json.Unmarshal(startRec.Body.Bytes(), &setup) != nil {
		t.Fatalf("ops2 enroll start = %d %s", startRec.Code, startRec.Body)
	}
	crossConfirm, _ := json.Marshal(map[string]string{"ticket": step.Ticket, "token": setup.Token, "code": rig.code(t, setup.Secret, 0), "tenant": "other"})
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp", nil, string(crossConfirm)); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "MFA_CHALLENGE_INVALID") {
		t.Fatalf("cross-tenant enroll confirm = %d %s", rec.Code, rec.Body)
	}
	// Disable ops2 directly in DB (simulating concurrent disable while ticket is live): confirm must return 403 USER_DISABLED and leave 0 factors.
	if err := rig.st.DB().Model(&store.User{}).Where("id = ?", ops2.ID).Update("disabled_at", rig.now).Error; err != nil {
		t.Fatal(err)
	}
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp/enrollment", nil, `{"ticket":"`+step.Ticket+`"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "USER_DISABLED") {
		t.Fatalf("disabled enroll start = %d %s", rec.Code, rec.Body)
	}
	disabledConfirm, _ := json.Marshal(map[string]string{"ticket": step.Ticket, "token": setup.Token, "code": rig.code(t, setup.Secret, 0)})
	if rec := rig.do(http.MethodPost, "/api/v1/auth/login/mfa/totp", nil, string(disabledConfirm)); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "USER_DISABLED") {
		t.Fatalf("disabled enroll confirm = %d %s", rec.Code, rec.Body)
	}
	if methods, err := tenant.MFAMethods(ops2.ID); err != nil || len(methods) != 0 {
		t.Fatalf("disabled ops2 got MFA methods %v (err=%v)", methods, err)
	}
}
