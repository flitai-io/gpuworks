package api

import (
	"encoding/json"
	"net/http"
	"slices"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// getSecuritySettings returns the platform security switches; any signed-in
// user may read them (the playground needs the preview policy and every
// client benefits from knowing whether /v1 requires a key).
func (a *apiHandlers) getSecuritySettings(w http.ResponseWriter, r *http.Request) {
	policy, err := a.d.Store.ReadSecurityPolicy()
	if err != nil {
		a.securitySettingsReadError(w, err)
		return
	}
	a.writeSecuritySettings(w, policy)
}

// patchSecuritySettings changes the fields the body names and leaves the rest;
// the router admits administrators only.
func (a *apiHandlers) patchSecuritySettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlaygroundPreviewNetwork       *bool           `json:"playground_preview_network"`
		InferenceOpenAccess            *bool           `json:"inference_open_access"`
		ContainerHostAccess            *bool           `json:"container_host_access"`
		HighRiskActionVerificationMode *string         `json:"high_risk_action_verification_mode"`
		WebTermGuardMode               *string         `json:"webterm_guard_mode"`
		FormerStepUpMode               json.RawMessage `json:"step_up_mode"`
		WebTermGuardAuthMode           *string         `json:"webterm_guard_auth_mode"`
		RequireMFAForPrivileged        *bool           `json:"require_mfa_for_privileged"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.FormerStepUpMode != nil {
		writeProductError(w, http.StatusBadRequest, messages.ErrorSecuritySettingRenamed,
			"step_up_mode is now high_risk_action_verification_mode",
			map[string]any{"old": "step_up_mode", "new": "high_risk_action_verification_mode"})
		return
	}
	if req.HighRiskActionVerificationMode != nil && !store.ValidHighRiskVerificationMode(*req.HighRiskActionVerificationMode) {
		writeProductError(w, http.StatusBadRequest, messages.ErrorHighRiskVerificationModeInvalid,
			"high_risk_action_verification_mode must be off, password, totp, or password_and_totp",
			map[string]any{"mode": *req.HighRiskActionVerificationMode})
		return
	}
	if req.WebTermGuardMode != nil && !store.ValidWebTermGuardMode(*req.WebTermGuardMode) {
		writeProductError(w, http.StatusBadRequest, messages.ErrorWebTermGuardModeInvalid,
			"webterm_guard_mode must be enforce, observe, or off",
			map[string]any{"mode": *req.WebTermGuardMode})
		return
	}
	if req.WebTermGuardAuthMode != nil && !store.ValidWebTermGuardAuthMode(*req.WebTermGuardAuthMode) {
		writeProductError(w, http.StatusBadRequest, messages.ErrorWebTermGuardAuthModeInvalid,
			"webterm_guard_auth_mode must be auto, password, totp, or password_and_totp",
			map[string]any{"mode": *req.WebTermGuardAuthMode})
		return
	}
	if req.ContainerHostAccess != nil && *req.ContainerHostAccess && !a.serverSettings().AllowContainerHostAccess() {
		writeProductError(w, http.StatusForbidden, messages.ErrorContainerHostAccessLockedByServerConfig,
			"server.yaml sets allow_container_host_access to false, so container_host_access cannot be enabled from the console; set allow_container_host_access: true in server.yaml and restart the server",
			map[string]any{"config_key": "allow_container_host_access"})
		return
	}
	guardMin, verificationMin := a.serverSettings().SecurityFloors()
	if req.WebTermGuardMode != nil && store.WebTermGuardModeLoosened(guardMin, *req.WebTermGuardMode) {
		writeSecuritySettingLocked(w, "webterm_guard_mode", "webterm_guard_min_mode", guardMin)
		return
	}
	if req.HighRiskActionVerificationMode != nil && store.HighRiskVerificationLoosened(verificationMin, *req.HighRiskActionVerificationMode) {
		writeSecuritySettingLocked(w, "high_risk_action_verification_mode", "high_risk_action_verification_min_mode", verificationMin)
		return
	}
	if req.WebTermGuardAuthMode != nil && !slices.Contains(store.WebTermGuardAuthModesFrom(verificationMin), *req.WebTermGuardAuthMode) {
		writeSecuritySettingLocked(w, "webterm_guard_auth_mode", "high_risk_action_verification_min_mode", verificationMin)
		return
	}
	policy, err := a.d.Store.ReadSecurityPolicy()
	if err != nil {
		a.securitySettingsReadError(w, err)
		return
	}
	// Validate target-mode prerequisites (local password / TOTP enrollment)
	// before prompting for step-up, and enforce for both interactive sessions
	// and write platform API tokens (any caller with a user account) so no
	// caller can lock administrators out.
	if req.HighRiskActionVerificationMode != nil {
		needPassword, needTOTP := store.HighRiskVerificationRequires(*req.HighRiskActionVerificationMode)
		if needPassword || needTOTP {
			claims, ok := a.claimsFromRequest(r)
			if !ok || claims.UserID == 0 {
				writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "an administrator account is required to enable step-up authentication", nil)
				return
			}
			if needPassword {
				hasPassword, err := a.userHasLocalPassword(r, claims)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err)
					return
				}
				if !hasPassword {
					writeProductError(w, http.StatusForbidden, messages.ErrorStepUpPasswordNotSet,
						"this account has no local password; set a local password or use TOTP step-up instead of enabling password step-up",
						map[string]any{"action": "security_settings"})
					return
				}
			}
			if needTOTP {
				enrolled, err := a.userHasTOTP(r, claims)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err)
					return
				}
				if !enrolled {
					writeProductError(w, http.StatusForbidden, messages.ErrorStepUpMFANotEnrolled,
						"enroll two-factor authentication (TOTP) under Account → Two-factor authentication before enabling TOTP step-up",
						map[string]any{"action": "security_settings"})
					return
				}
			}
		}
	}
	if req.WebTermGuardAuthMode != nil && *req.WebTermGuardAuthMode != store.WebTermGuardAuthModeAuto {
		needPassword, needTOTP := store.HighRiskVerificationRequires(*req.WebTermGuardAuthMode)
		if needPassword || needTOTP {
			claims, ok := a.claimsFromRequest(r)
			if !ok || claims.UserID == 0 {
				writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "an administrator account is required to configure web terminal guard authentication", nil)
				return
			}
			if needPassword {
				hasPassword, err := a.userHasLocalPassword(r, claims)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err)
					return
				}
				if !hasPassword {
					writeProductError(w, http.StatusForbidden, messages.ErrorStepUpPasswordNotSet,
						"this account has no local password; set a local password or choose auto/TOTP mode instead",
						map[string]any{"action": "security_settings"})
					return
				}
			}
			if needTOTP {
				enrolled, err := a.userHasTOTP(r, claims)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err)
					return
				}
				if !enrolled {
					writeProductError(w, http.StatusForbidden, messages.ErrorStepUpMFANotEnrolled,
						"enroll two-factor authentication (TOTP) under Account → Two-factor authentication before requiring TOTP for web terminal guard",
						map[string]any{"action": "security_settings"})
					return
				}
			}
		}
	}
	if req.RequireMFAForPrivileged != nil && *req.RequireMFAForPrivileged && !policy.RequireMFAForPrivileged {
		claims, ok := a.claimsFromRequest(r)
		if !ok || claims.UserID == 0 {
			writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "an administrator account is required to require two-factor authentication", nil)
			return
		}
		enrolled, err := a.userHasTOTP(r, claims)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !enrolled {
			writeProductError(w, http.StatusForbidden, messages.ErrorStepUpMFANotEnrolled,
				"enroll two-factor authentication (TOTP) under Account → Two-factor authentication before requiring MFA for privileged accounts",
				map[string]any{"action": "security_settings"})
			return
		}
	}
	loosening := (req.PlaygroundPreviewNetwork != nil && *req.PlaygroundPreviewNetwork && !policy.PlaygroundPreviewNetwork) ||
		(req.InferenceOpenAccess != nil && *req.InferenceOpenAccess && !policy.InferenceOpenAccess) ||
		(req.ContainerHostAccess != nil && *req.ContainerHostAccess && !policy.ContainerHostAccess) ||
		(req.HighRiskActionVerificationMode != nil && store.HighRiskVerificationLoosened(policy.EffectiveHighRiskVerificationMode(), *req.HighRiskActionVerificationMode)) ||
		(req.WebTermGuardMode != nil && store.WebTermGuardModeLoosened(policy.EffectiveWebTermGuardMode(), *req.WebTermGuardMode)) ||
		(req.WebTermGuardAuthMode != nil && policy.AtLeast(guardMin, verificationMin).WebTermGuardAuthModeLoosened(*req.WebTermGuardAuthMode)) ||
		(req.RequireMFAForPrivileged != nil && !*req.RequireMFAForPrivileged && policy.RequireMFAForPrivileged)
	if loosening && !a.requireStepUp(w, r, "security_settings") {
		return
	}
	if req.HighRiskActionVerificationMode != nil {
		policy.HighRiskActionVerificationMode = *req.HighRiskActionVerificationMode
	}
	if req.WebTermGuardMode != nil {
		policy.WebTermGuardMode = *req.WebTermGuardMode
	}
	if req.WebTermGuardAuthMode != nil {
		policy.WebTermGuardAuthMode = *req.WebTermGuardAuthMode
	}
	if req.PlaygroundPreviewNetwork != nil {
		policy.PlaygroundPreviewNetwork = *req.PlaygroundPreviewNetwork
	}
	if req.InferenceOpenAccess != nil {
		policy.InferenceOpenAccess = *req.InferenceOpenAccess
	}
	if req.ContainerHostAccess != nil {
		policy.ContainerHostAccess = *req.ContainerHostAccess
	}
	if req.RequireMFAForPrivileged != nil {
		policy.RequireMFAForPrivileged = *req.RequireMFAForPrivileged
	}
	if err := a.d.Store.SetSecurityPolicyAudited(r.Context(), a.audit(r), policy); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Return the policy just committed. A second read could fail after the
	// successful write and incorrectly tell the caller the update failed.
	a.writeSecuritySettings(w, policy)
}

// effectiveSecurityPolicy is the stored policy under server.yaml's floors. A
// failed read returns the defaults under the same floors, with the error.
func (a *apiHandlers) effectiveSecurityPolicy() (store.SecurityPolicy, error) {
	policy, err := a.d.Store.ReadSecurityPolicy()
	return a.withSecurityFloors(policy), err
}

func (a *apiHandlers) withSecurityFloors(policy store.SecurityPolicy) store.SecurityPolicy {
	return policy.AtLeast(a.serverSettings().SecurityFloors())
}

// writeSecuritySettingLocked refuses a setting looser than its floor.
func writeSecuritySettingLocked(w http.ResponseWriter, setting, configKey, min string) {
	writeProductError(w, http.StatusForbidden, messages.ErrorSecuritySettingLockedByServerConfig,
		"server.yaml sets "+configKey+" to "+min+", so "+setting+" cannot be set looser from the console; change "+configKey+" in server.yaml and restart the server",
		map[string]any{"setting": setting, "config_key": configKey, "min_mode": min})
}

func (a *apiHandlers) writeSecuritySettings(w http.ResponseWriter, policy store.SecurityPolicy) {
	srv := a.serverSettings()
	guardMin, verificationMin := srv.SecurityFloors()
	policy = policy.AtLeast(guardMin, verificationMin)
	allowHost := srv.AllowContainerHostAccess()
	writeJSON(w, http.StatusOK, dto.SecuritySettings{
		PlaygroundPreviewNetwork:        policy.PlaygroundPreviewNetwork,
		InferenceOpenAccess:             policy.InferenceOpenAccess,
		ContainerHostAccess:             allowHost && policy.ContainerHostAccess,
		AllowContainerHostAccess:        allowHost,
		WebTermMaxMode:                  srv.WebTermMaxMode(),
		ConsoleUpgrade:                  srv.ConsoleUpgrade(),
		HighRiskActionVerificationMode:  policy.EffectiveHighRiskVerificationMode(),
		WebTermGuardMode:                policy.EffectiveWebTermGuardMode(),
		HighRiskActionVerificationModes: store.HighRiskVerificationModesFrom(verificationMin),
		WebTermGuardModes:               store.WebTermGuardModesFrom(guardMin),
		WebTermGuardAuthMode:            policy.EffectiveWebTermGuardAuthMode(),
		WebTermGuardAuthModes:           store.WebTermGuardAuthModesFrom(verificationMin),
		RequireMFAForPrivileged:         policy.RequireMFAForPrivileged,
	})
}

func (a *apiHandlers) securitySettingsReadError(w http.ResponseWriter, err error) {
	if a.d.Log != nil {
		a.d.Log.Warn("security settings read failed", "err", err)
	}
	writeProductError(w, http.StatusInternalServerError, ErrorSecuritySettingsUnavailable, "security settings could not be read; retry or inspect the server log", nil)
}
