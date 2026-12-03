package store

import "time"

// InstalledApp is one installed app (docs/reference/app-format.md): which of
// its kept versions (AppVersion, the compose file kept whole) is current.
// Nothing else about the app is stored; its title, services, capabilities
// and entry mode are read from that file.
//
// Ownership: platform.
type InstalledApp struct {
	Name   string `gorm:"primaryKey;size:40"` // the compose file's name
	Source string `gorm:"size:16;not null"`   // approw.SourceBuiltin | approw.SourceImported
	// CurrentVersionID is the app_versions row new instances run.
	CurrentVersionID uint `gorm:"not null;default:0"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// TableName keeps the table named after what it holds.
func (InstalledApp) TableName() string { return "apps" }

// AppGrant is one risky capability (appspec.Cap*) an administrator granted
// an installed app when importing it: the app runs with what its file
// declares and is granted. A new import replaces the app's grants with
// exactly the granted and declared ones; a built-in app is granted what it
// declares when it is seeded.
//
// Ownership: platform.
type AppGrant struct {
	App        string `gorm:"primaryKey;size:40"` // apps.name
	Capability string `gorm:"primaryKey;size:32"` // appspec.Cap*, a risky one
	CreatedAt  time.Time
}

// AppInstance is one instance of an installed app. Its desired state is
// rendered from the app's compose file whenever it is sent.
//
// Ownership: platform.
type AppInstance struct {
	ID   string `gorm:"primaryKey;size:16;index:idx_app_instances_node,priority:2;index:idx_app_instances_created,priority:2"` // "app-" + 12 hex
	Name string `gorm:"size:40;not null;uniqueIndex"`                                                                          // unique slug
	// App names the installed app; the index serves the instances of one
	// app (a re-import's generation bump, a delete's check).
	App string `gorm:"size:40;not null;index"`
	// NodeID with ID: the node's instances in ID order without a sort (its
	// desired state, its port allocation, its offline handling).
	NodeID    uint `gorm:"not null;index:idx_app_instances_node,priority:1"`
	StorageID uint `gorm:"not null;default:0"` // 0: the app keeps no data
	// VersionID is the app_versions row the instance runs: its app's
	// current one unless it was moved to another version alone.
	VersionID uint   `gorm:"not null;default:0"`
	Desired   string `gorm:"size:16;not null"` // approw.DesiredRunning | approw.DesiredStopped
	// Generation increases whenever the container must be recreated.
	Generation int64 `gorm:"not null;default:1"`
	// State, Code and Message are the latest observation (proto.AppStatus),
	// or approw.StatePending / approw.StateNodeOffline set by the server.
	State   string `gorm:"size:16;not null"`
	Code    string `gorm:"size:64;not null;default:''"`
	Message string `gorm:"size:512;not null;default:''"`
	// Step, ProbeStatus and ProbeError belong to the same observation: what
	// a starting instance is doing (proto.AppStep*) and what its health
	// probe last saw (proto.AppProbe: an HTTP status, or the class of the
	// connection error), kept with an APP_UNHEALTHY failure too. Cleared
	// whenever State, Code and Message are.
	Step        string `gorm:"size:32;not null;default:''"`
	ProbeStatus int    `gorm:"not null;default:0"`
	ProbeError  string `gorm:"size:32;not null;default:''"`
	// EntryPort is the server port in front of the web interface; 0 while
	// none is assigned. Unique among assigned ports (a partial index).
	EntryPort   int `gorm:"not null;default:0"`
	WebPort     int `gorm:"not null;default:0"`
	GatewayPort int `gorm:"not null;default:0"`
	// GatewayKeyID is the api_keys row the app reaches the gateway with;
	// GatewayKeyCipher is that key sealed with the store's secretbox, so the
	// desired state can hand it to the container.
	GatewayKeyID     uint   `gorm:"not null;default:0;index"`
	GatewayKeyCipher string `gorm:"size:512;not null;default:''"`
	// The sandbox endpoint as the node last reported it.
	SandboxAvailable   bool   `gorm:"not null;default:false"`
	SandboxReason      string `gorm:"size:256;not null;default:''"`
	SandboxContainers  int    `gorm:"not null;default:0"`
	SandboxMemoryBytes int64  `gorm:"not null;default:0"`
	// CreatedAt with ID orders the management list without a sort.
	CreatedAt time.Time `gorm:"index:idx_app_instances_created,priority:1"`
	UpdatedAt time.Time
}
