package store

// DeploymentsWithRoutingRules is the tenant's deployments that set gateway
// routing rules of their own (Deployment.RoutingOverride), by id: the
// platform settings list them beside the defaults they override.
func (t *TenantStore) DeploymentsWithRoutingRules() ([]Deployment, error) {
	var ds []Deployment
	err := t.deployments(t.reader()).Where("routing_slow_start_set OR routing_slow_replica_set").Order("id").Find(&ds).Error
	return ds, err
}

// MultiReplicaDeployments is the tenant's active deployments that ask for
// more than one replica, by id: those the gateway routing rules may apply to,
// for the platform settings' preview.
func (t *TenantStore) MultiReplicaDeployments() ([]Deployment, error) {
	var ds []Deployment
	err := t.deployments(t.reader()).Where("desired_state = ? AND replicas > 1", string(DeployActive)).Order("id").Find(&ds).Error
	return ds, err
}
