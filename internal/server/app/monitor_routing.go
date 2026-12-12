package app

import (
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/monitorapi"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// routingGateway is the serving gateway's word on a deployment's replicas
// (proxy.Proxy.RoutingReplicas).
type routingGateway interface {
	RoutingReplicas(deploymentID uint) ([]routingrules.ReplicaView, bool)
}

// monitorRouting is the routing views' reads (monitorapi.Deps.Routing,
// RoutingEvents): whether the rules apply to a deployment is the deployment
// package's word (deployment.RoutingApplicable), what the gateway does with
// its replicas the gateway's.
type monitorRouting struct {
	store   *store.Store
	gateway routingGateway
}

// replicas is the gateway's view of a deployment's replicas and whether the
// routing rules apply to it; an applicable deployment the gateway does not
// route now (stopped, starting) has no replicas.
func (m *monitorRouting) replicas(id uint) ([]routingrules.ReplicaView, bool) {
	dep, err := m.store.GetDeployment(id)
	if err != nil || !deployment.RoutingApplicable(dep) {
		return nil, false
	}
	if m.gateway == nil {
		return nil, true
	}
	views, _ := m.gateway.RoutingReplicas(id)
	return views, true
}

// events is a deployment's newest routing changes, newest first.
func (m *monitorRouting) events(id uint, limit int) ([]monitorapi.RoutingEventRef, error) {
	rows, err := m.store.DeploymentEventsByCode(id, routingrules.EventCodes, limit)
	if err != nil {
		return nil, err
	}
	out := make([]monitorapi.RoutingEventRef, 0, len(rows))
	for _, ev := range rows {
		out = append(out, monitorapi.RoutingEventRef{InstanceUUID: ev.InstanceUUID, Code: ev.Code, Data: ev.Data, CreatedAtMS: ev.CreatedAt.UnixMilli()})
	}
	return out, nil
}
