package api

import (
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/planning"
)

type pdRoleScaleRequest struct {
	From *int `json:"from"`
	To   *int `json:"to"`
}

// pdScaleRequest is PUT /deployments/{id}/pd/scale (ADR 0159): role-level
// scaling by count with optimistic concurrency (from/to), optional explicit
// instance removals, per-request drain timeout (0..3600s), and timeline reason.
type pdScaleRequest struct {
	Roles               map[string]pdRoleScaleRequest `json:"roles"`
	Remove              []string                      `json:"remove,omitempty"`
	DrainTimeoutSeconds *int                          `json:"drain_timeout_seconds,omitempty"`
	Reason              string                        `json:"reason,omitempty"`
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
	roles := make(map[string]planning.PDRoleScaleSpec, len(req.Roles))
	roleNames := make([]string, 0, len(req.Roles))
	for role := range req.Roles {
		roleNames = append(roleNames, role)
	}
	slices.Sort(roleNames)
	for _, role := range roleNames {
		spec := req.Roles[role]
		if spec.From == nil {
			field := "roles." + role + ".from"
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, field+" is required", map[string]any{"field": field, "detail": "required"})
			return
		}
		if spec.To == nil {
			field := "roles." + role + ".to"
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, field+" is required", map[string]any{"field": field, "detail": "required"})
			return
		}
		roles[role] = planning.PDRoleScaleSpec{From: *spec.From, To: *spec.To}
	}
	domainReq := deployment.PDScaleRequest{
		Roles:               roles,
		Remove:              req.Remove,
		DrainTimeoutSeconds: req.DrainTimeoutSeconds,
		Reason:              req.Reason,
	}
	updated, err := change.Apply(r.Context(), a.audit(r), domainReq, platformGrowthRefusal(r.Context()), a.operatorName(r))
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.deploymentAnswer(r, updated))
}
