// Package approw holds the rows of apps as the store hands them out and
// takes them in: installed apps and their instances. It is a leaf (proto and
// appspec only), so the store can return these types and package apps can declare the
// store methods it calls without importing the store.
package approw

import (
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Topic is the bus topic of app changes. The key is an instance ID for an
// instance change and "catalog:" + the app name for an installed app's.
const Topic = "app"

// CatalogKey is the bus key of an installed app's change.
func CatalogKey(name string) string { return "catalog:" + name }

// Change reasons on Topic.
const (
	ChangeInstalled = "installed" // an app was installed or replaced
	ChangeRemoved   = "removed"   // an installed app was deleted
	ChangeCreated   = "created"
	ChangeDesired   = "desired" // start, stop or restart
	ChangeKey       = "key"     // its gateway key was replaced
	ChangeContent   = "content" // its app's compose changed: a new generation
	ChangeState     = "state"   // a state the server set
	ChangeStatus    = "status"  // what its node reported
	ChangeDeleted   = "deleted" // the instance is gone
	ChangeEntry     = "entry"   // it was given an entry port
)

// Sources of an installed app.
const (
	// SourceBuiltin: shipped with the server and seeded at start; it cannot
	// be replaced or deleted through the API.
	SourceBuiltin = "builtin"
	// SourceImported: imported by an administrator.
	SourceImported = "imported"
)

// App is one installed app. Compose is its current version's compose file
// verbatim (what it means is appspec.Parse's to say), with that version's
// row (VersionID), semantic version ("" for none), digest, origin and
// repository. Grants are the risky capabilities an administrator granted it
// (appspec.Cap*), in name order.
type App struct {
	Name       string
	Source     string
	Compose    string
	VersionID  uint
	Version    string
	Digest     string
	Origin     string
	Repository string
	Grants     []string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Granted reports whether the app was granted capability.
func (a App) Granted(capability string) bool {
	for _, g := range a.Grants {
		if g == capability {
			return true
		}
	}
	return false
}

// Desired states of an instance.
const (
	DesiredRunning = "running"
	DesiredStopped = "stopped"
)

// States the server sets itself; the others are what the node reports
// (proto.App*).
const (
	// StatePending: not yet reported by its node for its current generation.
	StatePending = "pending"
	// StateNodeOffline: its node is offline. The instance is not moved: its
	// data may be on that node.
	StateNodeOffline = "node_offline"
)

// Instance is one instance of an installed app.
type Instance struct {
	ID        string // proto.ValidAppID
	Name      string
	App       string
	NodeID    uint
	StorageID uint // 0: the app keeps no data
	// VersionID is the kept version of its app it runs (Version.ID): the
	// app's current one unless the instance was moved alone.
	VersionID uint
	Desired   string
	// Generation increases whenever the container must be recreated.
	Generation int64
	// State, Code and Message are the latest observation, or a state the
	// server set. Code is a stable failure code (proto.ErrorApp* or a
	// server code), Message its English detail.
	State   string
	Code    string
	Message string
	// Step is what a starting instance is doing (proto.AppStep*) and Probe
	// what its health probe last saw (zero: nothing), as its node reported.
	Step  string
	Probe proto.AppProbe
	// EntryPort is the server port in front of the web interface; 0 while
	// none is assigned.
	EntryPort   int
	WebPort     int
	GatewayPort int
	// GatewayKeyID is the api_keys row the app reaches the gateway with.
	GatewayKeyID uint
	Sandbox      Sandbox
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Sandbox is the sandbox endpoint as the node last reported it.
type Sandbox struct {
	Available   bool
	Reason      string
	Containers  int
	MemoryBytes int64
}

// NewInstance is what placement decided for a new instance.
type NewInstance struct {
	ID          string
	Name        string
	App         string
	NodeID      uint
	StorageID   uint
	WebPort     int
	GatewayPort int
	// UserID owns the gateway key: the administrator who created it.
	UserID uint
}

// Node is what apps need of a node. ServerURL is the server address its
// agent was installed to reach ("" when none was recorded, as for a node
// the server dials): the console's external base URL as the server knows
// it (${GPUWORKS_CONSOLE_URL}).
type Node struct {
	ID        uint
	UUID      string
	Name      string
	ServerURL string
	// CPUCores is the node's logical CPU count as its agent reported it
	// (0: unknown).
	CPUCores int
}

// Storage is what apps need of a storage. Default is the storage new
// work goes to unless told otherwise.
type Storage struct {
	ID      uint
	Name    string
	Type    string
	Enabled bool
	Default bool
}

// StatusReport is one instance's observed state from the node that sent it.
type StatusReport struct {
	NodeID uint
	Status proto.AppStatus
}

// PutResult is what installing an app did: whether it was new, replaced, or
// already held that content; the instances it gave a new generation, and
// those of them it gave the ports the new content needs (Assigned).
type PutResult struct {
	Created  bool
	Replaced bool
	Bumped   []string
	Assigned []string
}

// PortAssignment gives an existing instance the ports its app's new content
// needs and it lacks (0: that port is not assigned).
type PortAssignment struct {
	ID          string
	WebPort     int
	GatewayPort int
}

// Errors the store's app methods return; errors.Is tells them apart.
var (
	// ErrNotFound: no such app, instance, node or storage.
	ErrNotFound = errors.New("not found")
	// ErrSourceConflict: the app is installed from another source (a
	// builtin app cannot be replaced by an import, nor an imported one by the
	// seed).
	ErrSourceConflict = errors.New("the app is installed from another source")
	// ErrInUse: the app still has instances.
	ErrInUse = errors.New("the app has instances")
	// ErrNameTaken: another instance has the name.
	ErrNameTaken = errors.New("the app instance name is taken")
	// ErrNotInstalled: the instance's app is not installed.
	ErrNotInstalled = errors.New("the app is not installed")
	// ErrPortsChanged: a port assignment no longer fits its instance (it
	// is gone, or holds that port already).
	ErrPortsChanged = errors.New("the instance's ports changed meanwhile")
)
