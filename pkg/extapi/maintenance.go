package extapi

const (
	CapMaintenance           = "lifecycle.maintenance"
	PathMaintenance          = "/gwx/v1/maintenance"
	PathHostMaintenanceReady = "/host/v1/maintenance/ready"
)

// MaintenanceReadiness says whether the installed version may admit work.
type MaintenanceReadiness struct {
	Ready bool `json:"ready"`
}
