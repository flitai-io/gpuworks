package api

import (
	"errors"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func backgroundPolicyDTO(p diagnostics.BackgroundPolicy, localApplyFailed bool) dto.BackgroundDebugPolicy {
	return dto.BackgroundDebugPolicy{Enabled: p.Enabled, RetentionMinutes: p.RetentionMinutes, ServerMaxMiB: p.ServerMaxMiB, AgentMaxMiB: p.AgentMaxMiB, LocalApplyFailed: localApplyFailed,
		Limits: dto.BackgroundDebugLimits{MinRetentionMinutes: 1, MaxRetentionMinutes: diagnostics.MaxRetentionMinutes, MinCapacityMiB: 1, MaxServerMiB: diagnostics.MaxServerMiB, MaxAgentMiB: diagnostics.MaxAgentMiB}}
}

func (a *apiHandlers) getBackgroundPolicy(w http.ResponseWriter, _ *http.Request) {
	if a.d.Diagnostics == nil {
		writeUnavailable(w, ErrorDiagnosticsUnavailable, "background diagnostics are unavailable", nil)
		return
	}
	policy, known := a.d.Diagnostics.BackgroundPolicy()
	if !known {
		var params map[string]any
		if a.d.Diagnostics.BackgroundPolicyNeedsRepair() {
			params = map[string]any{"defaults": backgroundPolicyDTO(diagnostics.DefaultBackgroundPolicy(), false)}
		}
		writeUnavailable(w, ErrorDiagnosticsUnavailable, "background policy could not be read", params)
		return
	}
	writeJSON(w, http.StatusOK, backgroundPolicyDTO(policy, a.d.Diagnostics.BackgroundPolicyApplyFailed()))
}

func (a *apiHandlers) putBackgroundPolicy(w http.ResponseWriter, r *http.Request) {
	if a.d.Diagnostics == nil {
		writeUnavailable(w, ErrorDiagnosticsUnavailable, "background diagnostics are unavailable", nil)
		return
	}
	var req dto.BackgroundDebugPolicyUpdate
	invalid := func(w http.ResponseWriter, _ error) {
		writeProductError(w, http.StatusBadRequest, messages.ErrorBackgroundDebugPolicyInvalid, "provide the complete background diagnostics policy", map[string]any{"field": "body"})
	}
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: 64 << 10, Invalid: invalid}) {
		return
	}
	if req.Enabled == nil {
		invalid(w, nil)
		return
	}
	p, err := a.d.Diagnostics.UpdateBackgroundPolicy(r.Context(), diagnostics.BackgroundPolicy{
		Enabled: *req.Enabled, RetentionMinutes: req.RetentionMinutes, ServerMaxMiB: req.ServerMaxMiB, AgentMaxMiB: req.AgentMaxMiB,
	}, a.d.Store.SettingRowWriter(a.audit(r)))
	if err != nil {
		var pe *messages.ProductError
		if errors.As(err, &pe) && pe.Code() == messages.ErrorBackgroundDebugPolicyInvalid {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, backgroundPolicyDTO(p, a.d.Diagnostics.BackgroundPolicyApplyFailed()))
}
