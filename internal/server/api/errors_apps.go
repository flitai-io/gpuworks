package api

// App codes the api layer raises itself (apps.go, node_delete.go); the rest
// come from package messages.
const (
	// ErrorAppsNotConfigured: this server was assembled without apps.
	ErrorAppsNotConfigured = "APPS_NOT_CONFIGURED"
	// ErrorNodeDeleteHasApps: app instances are placed on the node; delete
	// them first.
	ErrorNodeDeleteHasApps = "NODE_DELETE_HAS_APPS"
)
