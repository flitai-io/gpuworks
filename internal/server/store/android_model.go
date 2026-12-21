package store

import "gpuworks.ai/gpuworks/internal/proto"

// CanDeleteNodeFiles also respects agent ownership. The Android app
// manages its private directory and has no filesystem eviction RPC.
func CanDeleteNodeFiles(node *Node, storage *Storage) bool {
	return node != nil && node.OS != "android" && NodeFilesDeletable(storage)
}

// BindAndroidModel links the original model-less native deployment when
// the node first registers the matching files. Subsequent reconnects leave
// the operator's health policy alone.
func (s *Store) BindAndroidModel(nodeID uint, uuid, profile string, modelID uint) error {
	query := tenantDeployments(s.db, DefaultTenantID).Where("served_name = ? AND node_id = ? AND engine = ? AND template_spec_name = ? AND model_id = 0", "android-"+uuid, nodeID, proto.AndroidEngine, profile)
	var id uint
	if err := query.Limit(1).Pluck("id", &id).Error; err != nil || id == 0 {
		return err
	}
	res := tenantDeployments(s.db, DefaultTenantID).Where("id = ? AND model_id = 0", id).Updates(map[string]any{"model_id": modelID, "health_check": true, "health_check_threshold_sec": DefaultHealthCheckThresholdSec})
	if res.Error == nil && res.RowsAffected > 0 {
		s.Bus.PublishChange("deployment", uintKey(id), "health_check")
	}
	return res.Error
}
