package extapi

const (
	// EnvStartupMode identifies a maintenance-aware process before the handshake.
	EnvStartupMode           = "GWX_STARTUP_MODE"
	StartupInstalled         = "installed"
	StartupUpgrade           = "upgrade"
	CapMaintenance           = "lifecycle.maintenance"
	PathMaintenance          = "/gwx/v1/maintenance"
	PathHostMaintenanceReady = "/host/v1/maintenance/ready"
)

// MaintenanceReadiness says whether the installed version may admit work.
type MaintenanceReadiness struct {
	Ready bool `json:"ready"`
}
