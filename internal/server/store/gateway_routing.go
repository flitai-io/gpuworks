package store

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/routingrules"
)

// GatewayRoutingRules is the stored platform routing rules
// (SettingGatewayRouting), "" when none were saved; routingrules decodes it.
func (s *Store) GatewayRoutingRules() (string, error) {
	return s.LookupSetting(SettingGatewayRouting)
}

// SetGatewayRoutingRules saves the platform routing rules, an encoded
// routingrules.Rules, under the business write admission (SetBusinessSetting).
func (s *Store) SetGatewayRoutingRules(ctx context.Context, raw string) error {
	return s.SetBusinessSetting(ctx, SettingGatewayRouting, raw)
}

// SetDeploymentRoutingRules saves the routing rules a deployment sets for
// itself (validated by the caller), by id, and announces the deployment
// changed so the gateway applies them. The caller has read the deployment in
// its tenant.
func (s *Store) SetDeploymentRoutingRules(id uint, o routingrules.Override) error {
	res := acrossTenants(s.db).db.Model(&Deployment{}).Where("id = ?", id).Select(deploymentRoutingColumns).Updates(&Deployment{Routing: routingRulesOf(o)})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	s.Bus.PublishChange("deployment", uintKey(id), "routing")
	return nil
}

// SetInstanceRouteControl saves an administrator's routing control of an
// instance (Instance.RoutePaused, Instance.RouteMaxInflight), by UUID,
// records it on the instance's timeline as code with params, and announces
// the instance changed so the gateway applies it at once. It returns the
// updated row. The caller has read the instance in its tenant.
func (s *Store) SetInstanceRouteControl(uuid string, paused bool, limit int, code string, params map[string]any) (*Instance, error) {
	res := acrossTenants(s.db).db.Model(&Instance{}).Where("uuid = ?", uuid).
		Updates(map[string]any{"route_paused": paused, "route_max_inflight": limit})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	var inst Instance
	if err := acrossTenants(s.db).db.Where("uuid = ?", uuid).First(&inst).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.AddInstanceEventCode(&inst, routingrules.EventKind, code, params)
	s.Bus.PublishChange("instance", inst.UUID, "route_control")
	return &inst, nil
}

// DeploymentsWithRoutingRulesAcrossTenants is every deployment that sets
// routing rules of its own, by id: the platform settings list them beside
// the defaults they override.
func (s *Store) DeploymentsWithRoutingRulesAcrossTenants() ([]Deployment, error) {
	var rows []Deployment
	err := acrossTenants(s.reader()).db.Where("routing_slow_start_set OR routing_slow_replica_set").Order("id").Find(&rows).Error
	return rows, err
}
