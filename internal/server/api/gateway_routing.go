package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Gateway routing (docs/reference/openai-gateway.md, 副本选择与重试): the
// platform's rules, a deployment's own, an administrator's control of one
// replica, and the routing view. The use cases are deployment.Routing's;
// these handlers decode, call and map.

// routingObservationRange is the span of the deployment routing view's
// share series.
const routingObservationRange = time.Hour

// routingRoutes mounts the gateway routing routes: the platform's rules,
// a deployment's own and its routing view, and one replica's control.
func (a *apiHandlers) routingRoutes(r chi.Router) {
	r.Get("/gateway-routing", a.getGatewayRouting)
	r.Put("/gateway-routing", a.putGatewayRouting)
	r.Post("/gateway-routing/preview", a.previewGatewayRouting)
	r.Get("/deployments/{id}/routing", a.getDeploymentRouting)
	r.Put("/deployments/{id}/routing/rules", a.putDeploymentRoutingRules)
	r.Post("/deployments/{id}/routing/rules/preview", a.previewDeploymentRoutingRules)
	r.Put("/instances/{uuid}/routing", a.putInstanceRouting)
}

// routing is the routing use cases over the store and the serving gateway's
// measures, read through the monitor service.
func (a *apiHandlers) routing() *deployment.Routing {
	return deployment.NewRouting(a.d.Store, monitorMeasures{a.d.Monitor})
}

// monitorMeasures reads the gateway's measures of a deployment's replicas
// from the monitor service (MonitorService.RoutingReplicas).
type monitorMeasures struct{ m MonitorService }

func (g monitorMeasures) RoutingMeasures(id uint) []deployment.ReplicaMeasure {
	if g.m == nil {
		return nil
	}
	rows, _ := g.m.RoutingReplicas(id)
	out := make([]deployment.ReplicaMeasure, 0, len(rows))
	for _, r := range rows {
		m := deployment.ReplicaMeasure{InstanceUUID: r.InstanceUUID, RunSlots: r.RunSlots, TTFTSamples: r.TTFTSamples}
		if r.TTFTMs != nil {
			m.TTFTMs = *r.TTFTMs
		}
		out = append(out, m)
	}
	return out
}

// writeRoutingErr answers a routing use case's refusal: a value out of its
// bounds, rules or a control for a deployment they do not apply to, a pause
// of the last replica taking requests; else the store's failure.
func writeRoutingErr(w http.ResponseWriter, err error, instance string, deploymentID uint) {
	var fe *deployment.RoutingFieldError
	switch {
	case errors.As(err, &fe) && len(fe.Values) > 0:
		writeProductError(w, http.StatusBadRequest, ErrorRoutingValueInvalid, fe.Error(), map[string]any{"field": fe.Field, "values": fe.Values})
	case errors.As(err, &fe):
		writeProductError(w, http.StatusBadRequest, ErrorRoutingValueOutOfRange, fe.Error(), map[string]any{"field": fe.Field, "min": fe.Min, "max": fe.Max})
	case errors.Is(err, deployment.ErrRoutingNotApplicable):
		writeProductError(w, http.StatusConflict, ErrorRoutingNotApplicable, err.Error(), map[string]any{"deployment": deploymentID})
	case errors.Is(err, deployment.ErrRoutingLastReplica):
		writeProductError(w, http.StatusConflict, ErrorRoutingLastReplica, err.Error(), map[string]any{"instance": instance})
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// gatewayRoutingSettings is the platform rules beside the caller's
// deployments that set rules of their own: a caller sees only its tenant's.
func (a *apiHandlers) gatewayRoutingSettings(r *http.Request, rules deployment.RoutingPlatformRules) (dto.GatewayRoutingSettings, error) {
	deps, err := a.inTenant(r).DeploymentsWithRoutingRules()
	if err != nil {
		return dto.GatewayRoutingSettings{}, err
	}
	rows := deployment.Overrides(deps)
	out := dto.GatewayRoutingSettings{Rules: routingRulesDTO(rules), Dictionary: routingDictionaryDTO(deployment.RoutingBounds()), Overrides: make([]dto.RoutingOverrideRow, 0, len(rows))}
	for _, row := range rows {
		out.Overrides = append(out.Overrides, dto.RoutingOverrideRow{DeploymentID: row.DeploymentID, Name: row.Name, Override: routingOverrideDTO(row.Override)})
	}
	return out, nil
}

// getGatewayRouting is GET /api/v1/gateway-routing.
func (a *apiHandlers) getGatewayRouting(w http.ResponseWriter, r *http.Request) {
	rules, err := a.routing().Platform()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out, err := a.gatewayRoutingSettings(r, rules)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// putGatewayRouting is PUT /api/v1/gateway-routing.
func (a *apiHandlers) putGatewayRouting(w http.ResponseWriter, r *http.Request) {
	var req dto.RoutingRules
	if !decodeJSONBody(w, r, &req) {
		return
	}
	saved, err := a.routing().SetPlatform(r.Context(), routingRulesOf(req))
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	out, err := a.gatewayRoutingSettings(r, saved)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// previewGatewayRouting is POST /api/v1/gateway-routing/preview: what the
// rules in the body would do to the caller's deployments now.
func (a *apiHandlers) previewGatewayRouting(w http.ResponseWriter, r *http.Request) {
	var req dto.RoutingRules
	if !decodeJSONBody(w, r, &req) {
		return
	}
	deps, err := a.inTenant(r).MultiReplicaDeployments()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	impact, err := a.routing().PreviewPlatform(routingRulesOf(req), deps)
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	writeJSON(w, http.StatusOK, dto.GatewayRoutingPreview{Deployments: impact.Deployments, Slow: routingJudgementsDTO(impact.Slow)})
}

// getDeploymentRouting is GET /api/v1/deployments/{id}/routing: whether the
// routing rules apply, the rules in force and what the gateway does.
func (a *apiHandlers) getDeploymentRouting(w http.ResponseWriter, r *http.Request) {
	dep, err := a.inTenant(r).Deployment(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	rules, err := a.routing().Deployment(dep)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := dto.DeploymentRouting{Applicable: rules.Applicable, Policy: deploy.NormalizeRoutingPolicy(dep.RoutingPolicy)}
	if !rules.Applicable {
		writeJSON(w, http.StatusOK, out)
		return
	}
	effective := routingEffectiveDTO(rules.Effective)
	override := routingOverrideDTO(rules.Override)
	dictionary := routingDictionaryDTO(deployment.RoutingBounds())
	platform := routingRulesDTO(rules.Platform)
	out.Rules, out.Override, out.Dictionary, out.Platform = &effective, &override, &dictionary, &platform
	if a.d.Monitor != nil {
		obs, _, err := a.d.Monitor.Routing(r.Context(), dep.ID, routingObservationRange)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		out.Observation = obs
	}
	writeJSON(w, http.StatusOK, out)
}

// putDeploymentRoutingRules is PUT /api/v1/deployments/{id}/routing/rules:
// the rules the deployment sets for itself; an absent rule follows the
// platform's.
func (a *apiHandlers) putDeploymentRoutingRules(w http.ResponseWriter, r *http.Request) {
	var req dto.RoutingOverride
	if !decodeJSONBody(w, r, &req) {
		return
	}
	dep, err := a.inTenant(r).Deployment(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	rules, err := a.routing().SetDeployment(dep, routingOverrideOf(req))
	if err != nil {
		writeRoutingErr(w, err, "", dep.ID)
		return
	}
	effective := routingEffectiveDTO(rules.Effective)
	override := routingOverrideDTO(rules.Override)
	writeJSON(w, http.StatusOK, dto.DeploymentRouting{Applicable: true, Policy: deploy.NormalizeRoutingPolicy(dep.RoutingPolicy), Rules: &effective, Override: &override})
}

// previewDeploymentRoutingRules is POST
// /api/v1/deployments/{id}/routing/rules/preview: what the rules in the body
// would do with the deployment's replicas now.
func (a *apiHandlers) previewDeploymentRoutingRules(w http.ResponseWriter, r *http.Request) {
	var req dto.RoutingOverride
	if !decodeJSONBody(w, r, &req) {
		return
	}
	dep, err := a.inTenant(r).Deployment(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	judged, err := a.routing().PreviewDeployment(dep, routingOverrideOf(req))
	if err != nil {
		writeRoutingErr(w, err, "", dep.ID)
		return
	}
	writeJSON(w, http.StatusOK, dto.DeploymentRoutingPreview{Replicas: routingJudgementsDTO(judged)})
}

// putInstanceRouting is PUT /api/v1/instances/{uuid}/routing: an
// administrator's routing control of one replica. A pause that would leave
// no replica taking requests is refused unless the body says force.
func (a *apiHandlers) putInstanceRouting(w http.ResponseWriter, r *http.Request) {
	var req dto.RoutingControlRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	tenant := a.inTenant(r)
	inst, err := tenant.InstanceByUUID(chi.URLParam(r, "uuid"))
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	dep, err := tenant.Deployment(inst.DeploymentID)
	if err != nil {
		writeRoutingErr(w, err, "", 0)
		return
	}
	user := ""
	if claims, ok := a.claimsFromRequest(r); ok {
		user = claims.Username
	}
	control := deployment.RoutingControl{Mode: deployment.RoutingControlMode(req.Mode), Limit: req.Limit}
	saved, err := a.routing().SetControl(dep, inst, control, req.Force, user)
	if err != nil {
		writeRoutingErr(w, err, inst.UUID, dep.ID)
		return
	}
	writeJSON(w, http.StatusOK, routingControlDTO(saved.RoutePaused, saved.RouteMaxInflight))
}
