package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/planning"
)

// pdScaleRequest is PUT /deployments/{id}/pd/scale (ADR 0159): role-level
// scaling by count with optimistic concurrency (from/to), optional explicit
// instance removals, per-request drain timeout (0..3600s), and timeline reason.
type pdScaleRequest struct {
	Roles               map[string]planning.PDRoleScaleSpec `json:"roles"`
	Remove              []string                            `json:"remove,omitempty"`
	DrainTimeoutSeconds *int                                `json:"drain_timeout_seconds,omitempty"`
	Reason              string                              `json:"reason,omitempty"`
}

// scalePD answers PUT /deployments/{id}/pd/scale (deployment.PDScaleChanges).
func (a *apiHandlers) scalePD(w http.ResponseWriter, r *http.Request) {
	deps := deployment.PDScaleDeps{
		Read:     a.inTenant(r),
		Store:    a.d.Store,
		Scaling:  a.scalingFor(r),
		Match:    a.deploymentUnitMatch,
		InFlight: a.d.Gateway.InFlight,
	}
	if a.d.Providers != nil {
		deps.ExternalCardLease = a.d.Providers.RequiresStopConfirmation
	}
	change, err := deployment.NewPDScaleChanges(deps).Of(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	var req pdScaleRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	updated, err := change.Apply(r.Context(), a.audit(r), deployment.PDScaleRequest(req), platformGrowthRefusal(r.Context()), a.operatorName(r))
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.deploymentAnswer(r, updated))
}
