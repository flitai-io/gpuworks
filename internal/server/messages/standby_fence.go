package messages

// Refusals for shadow-cluster standby fencing and maintenance write-freeze.
const (
	// ErrorClusterStandbyFenced: this cluster is running in fenced standby
	// mode; reads and activation work, while active control loops, agent
	// connections, writes and inference are refused until activated.
	ErrorClusterStandbyFenced = "CLUSTER_STANDBY_FENCED"
	// ErrorMaintenanceWriteFrozen: control-plane writes are frozen for
	// maintenance or migration; reads and inference remain available until
	// unfrozen.
	ErrorMaintenanceWriteFrozen = "MAINTENANCE_WRITE_FROZEN"
)
