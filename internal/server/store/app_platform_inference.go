package store

// The deployments and benchmark runs an app instance created through the
// platform API (ADR 0155): each row records the instance, and the instance
// reaches only its own. They are the default tenant's, where the apps'
// administrators are (deployment.Caller in the API). Every read below walks
// the app_instance_id index.

// AppInstanceDeploymentIDs are the deployments instance instanceID created,
// newest first, at most limit.
func (s *Store) AppInstanceDeploymentIDs(instanceID string, limit int) ([]uint, error) {
	var ids []uint
	err := tenantDeployments(markTenant(s.reader(), DefaultTenantID), DefaultTenantID).Where("app_instance_id = ?", instanceID).
		Order("id DESC").Limit(limit).Pluck("id", &ids).Error
	return ids, err
}

// CountAppInstanceDeployments counts the deployments instance instanceID
// created that are not being deleted.
func (s *Store) CountAppInstanceDeployments(instanceID string) (int64, error) {
	var n int64
	err := tenantDeployments(markTenant(s.reader(), DefaultTenantID), DefaultTenantID).Where("app_instance_id = ? AND desired_state <> ?", instanceID, DeployDeleting).Count(&n).Error
	return n, err
}

// AppInstanceBenchmarkIDs are the benchmark runs instance instanceID
// started, newest first, at most limit.
func (s *Store) AppInstanceBenchmarkIDs(instanceID string, limit int) ([]uint, error) {
	var ids []uint
	err := tenantBenchmarkRuns(markTenant(s.reader(), DefaultTenantID), DefaultTenantID).Where("app_instance_id = ?", instanceID).
		Order("id DESC").Limit(limit).Pluck("id", &ids).Error
	return ids, err
}

// CountAppInstanceActiveBenchmarks counts the benchmark runs instance
// instanceID started that have not ended.
func (s *Store) CountAppInstanceActiveBenchmarks(instanceID string) (int64, error) {
	var n int64
	err := tenantBenchmarkRuns(markTenant(s.reader(), DefaultTenantID), DefaultTenantID).
		Where("app_instance_id = ? AND state NOT IN ?", instanceID, []string{"done", "failed", "canceled"}).Count(&n).Error
	return n, err
}
