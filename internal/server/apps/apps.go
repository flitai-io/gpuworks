// Package apps is the server side of apps (docs/how-to/run-apps.md): the apps
// installed from compose files, the instances created from them, what each
// node is told to run for them, and the gateway that serves their
// connections to deployed models. It knows no app in particular: what an
// instance runs is rendered from its app's compose file through appspec.
//
// The package declares the store methods it calls (Store) and the hub's part
// (Nodes); *store.Store and *hub.Hub satisfy them, and the app package wires
// them in. It holds no row of its own: what it keeps in memory (parsed app
// files, the entry lookups) is rebuilt from the store.
package apps

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Store is what apps read and write: the installed apps, their instances,
// and the few node and storage facts placement needs.
type Store interface {
	// PutAppWithGrants installs or replaces app and gives its existing
	// instances the ports of ports in the same transaction; mounts, when
	// not nil, replaces the app's storage mount grants in it too.
	PutAppWithGrants(app approw.App, ports []approw.PortAssignment, mounts *[]approw.StorageMountGrant) (approw.PutResult, error)
	AppInstancesOfApp(app string) ([]approw.Instance, error)
	AppByName(name string) (approw.App, error)
	ListApps() ([]approw.App, error)
	DeleteApp(name, source string) error
	AppInstanceCount(app string) (int, error)

	// Kept versions (versions.go): an app's versions newest first, one with
	// its compose file, and moving one instance alone to a version.
	AppVersions(app string) ([]approw.Version, error)
	AppVersionByID(id uint) (approw.Version, error)
	AppVersionByDigest(app, digest string) (approw.Version, error)
	PutAppInstanceVersion(app, instanceID string, c approw.Content, ports []approw.PortAssignment) (approw.PutResult, error)
	// What the server remembers of the built-in apps (seed.go).
	AppBuiltins() (map[string]approw.Builtin, error)
	SetAppBuiltinSeeded(name, version, digest string) error
	SetAppBuiltinRemoved(name string, removed bool) error
	// App repositories (repositories.go).
	AppRepositories() ([]approw.Repository, error)
	AppRepository(name string) (approw.Repository, error)
	CreateAppRepository(name, url string) (approw.Repository, error)
	DeleteAppRepository(name string) error
	SetAppRepositoryIndex(name, digest string, serial uint64) error
	SetAppRepositoryError(name, code, message string) error

	CreateAppInstance(in approw.NewInstance) (approw.Instance, error)
	AppInstanceByID(id string) (approw.Instance, error)
	AppInstanceByName(name string) (approw.Instance, error)
	AppInstanceByEntryPort(port int) (approw.Instance, error)
	// AssignAppEntryPort gives instance id the first port of pool no other
	// instance holds, unless it already holds one of pool; it returns the
	// port, 0 when every port is taken.
	AssignAppEntryPort(id string, pool []int) (int, error)
	ListAppInstances() ([]approw.Instance, error)
	AppInstancesForNode(nodeID uint) ([]approw.Instance, error)
	TakenAppInstanceNames(names []string) (map[string]bool, error)
	AppInstanceCountsByNode() (map[uint]int, error)
	SetAppDesired(id string, running, restart bool) error
	SetAppServerState(id, state, code, message string) (bool, error)
	SetNodeAppsState(nodeID uint, from []string, exclude bool, state string) ([]string, error)
	ResetAppGatewayKey(id string, userID uint) error
	DeleteAppInstance(id string) (approw.Instance, error)
	AppGatewayKey(id string) (string, error)
	APIKeyPrefixByID(id uint) (string, error)

	AppNodeByID(id uint) (approw.Node, error)
	AppNodeByUUID(uuid string) (approw.Node, error)
	OnlineAppNodes() ([]approw.Node, error)
	AppStorage(id uint) (approw.Storage, error)
	AppStorageNodes(storageID uint) ([]approw.Node, error)
	// ImageCopies are the further references a node may pull image from:
	// the app's own sources and the image catalog's copies.
	ImageCopies(image string, sources []string) []string
}

// Nodes is the hub's part: which nodes are connected and what their agents
// can do, sending a node its app instances, and an instance's pull progress
// (kept in memory only).
type Nodes interface {
	Online(nodeUUID string) bool
	NodeCaps(nodeUUID string) []string
	PushToNode(nodeUUID string, su proto.StateUpdate) error
	AppProgress(id string) (float64, bool)
	ForgetAppProgress(id string)
}

// ImageRegistrar lists an app's images in the image catalog
// (store.RegisterAppImages).
type ImageRegistrar interface {
	RegisterAppImages(app string, images []approw.Image) (int, error)
}

// PullPlanner plans where a node pulls image from under its pull settings,
// copies being further references to the same image.
type PullPlanner func(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error)

// DefaultPorts are the node ports an instance's web interface and gateway
// endpoint are given, on the node's loopback. They are apart from the
// engine ports, so placing an app never races placing an engine.
var DefaultPorts = proto.PortRange{Start: 28200, End: 28999}

// Options assemble a Service.
type Options struct {
	Store    Store
	Nodes    Nodes
	Bus      *bus.Bus
	PlanPull PullPlanner
	// Ranks plans how the ranks of a job run over several nodes reach each
	// other; nil serves single-node runs only.
	Ranks RankPlanner
	// Ports overrides DefaultPorts (a harness's own range); zero keeps them.
	Ports proto.PortRange
	// EntryPorts are the server ports an instance in entry mode port can be
	// given (the entry port pool); empty leaves those instances without a
	// web entry.
	EntryPorts []int
	// IdentitySecret is the secret an instance verifies the entry's
	// identity header with; nil gives none.
	IdentitySecret func(instanceID string) string
	// CallToken is the token an instance of generation generation calls
	// other apps with (${GPUWORKS_APPS_TOKEN}); nil gives none.
	CallToken func(instanceID string, generation int64) string
	// PlatformToken is the token an instance of generation generation
	// reaches the platform API with (${GPUWORKS_PLATFORM_TOKEN}); nil gives
	// none.
	PlatformToken func(instanceID string, generation int64) string
	// Platform is the server's version string (internal/version.Version),
	// which apps' x-gpuworks.requires.platform is checked against.
	Platform string
	// Indexes keeps the repositories' verified indexes on the server's
	// disk; nil lists the embedded index only.
	Indexes *apprepo.Cache
	// HTTP reads added repositories (the server's outbound client, with
	// its proxy settings); nil refreshes none.
	HTTP *http.Client
	// Images lists installed apps' images in the image catalog; nil lists
	// none.
	Images ImageRegistrar
	// RunTokens derives a job run's endpoint tokens (RunTokens); nil gives
	// none.
	RunTokens func(runID string) RunTokens
	// RDMADockerArgs are the container options that give a container the
	// node's RDMA devices (the ones a multi-node rank gets on a host RDMA
	// network), for a job that declares rdma: true.
	RDMADockerArgs []string
	// WorkspaceLimits are the caps on workspaces (settings); nil or a
	// zero field keeps DefaultWorkspaceLimits.
	WorkspaceLimits func() WorkspaceLimits
	// GPUSamples is a card's latest telemetry (node UUID, device index);
	// nil reports none.
	GPUSamples func(nodeUUID string, index int) approw.GPUSample
	Log        *slog.Logger
}

// Service is apps behind the management API, the hub and the gateway.
type Service struct {
	store Store
	nodes Nodes
	bus   *bus.Bus
	plan  PullPlanner
	ranks RankPlanner
	ports proto.PortRange
	log   *slog.Logger
	// entryPorts is the entry port pool; identity derives an instance's
	// identity secret.
	entryPorts []int
	identity   func(instanceID string) string
	// callTokens derives an instance's apps token, platformTokens its
	// platform token.
	callTokens     func(instanceID string, generation int64) string
	platformTokens func(instanceID string, generation int64) string
	// runTokenFn derives a job run's endpoint tokens; rdmaArgs give a job's
	// container the node's RDMA devices.
	runTokenFn func(runID string) RunTokens
	rdmaArgs   []string
	// models registers directories of apps' data as platform models.
	models ModelRegistrar

	// specs are the parsed compose files of the installed apps.
	specs specCache
	// entries answer the entry's lookups by name and by port.
	entries entryCache
	// platform is the server's version; indexes, httpClient and images
	// are Options'.
	platform   string
	indexes    *apprepo.Cache
	httpClient *http.Client
	images     ImageRegistrar
	// embedded is the index embedded in the server (*embeddedIndex).
	embedded atomic.Value
	// calls answer the call lookups by name and by ID.
	calls callCache
	// directory is what callers may address, rebuilt when apps change.
	directory directoryCache
	// placeMu serializes creating and deleting instances, so two creations
	// are never given the same name or the same node ports.
	placeMu sync.Mutex
	// wsLimits and gpuSamples are Options'; touches throttles the
	// writes of workspaces' last use.
	wsLimits   func() WorkspaceLimits
	gpuSamples func(nodeUUID string, index int) approw.GPUSample
	touches    workspaceTouches
	// removals are the containers deleted instances and job runs leave on
	// their nodes, which the leader's loop tells the nodes to remove.
	removals nodeRemovals
}

// New builds the service.
func New(o Options) *Service {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	ports := o.Ports
	if !ports.Valid() {
		ports = DefaultPorts
	}
	return &Service{store: o.Store, nodes: o.Nodes, bus: o.Bus, plan: o.PlanPull, ranks: o.Ranks, ports: ports, log: o.Log,
		entryPorts: slices.Clone(o.EntryPorts), identity: o.IdentitySecret, callTokens: o.CallToken, platformTokens: o.PlatformToken,
		platform: o.Platform, indexes: o.Indexes, httpClient: o.HTTP, images: o.Images,
		runTokenFn: o.RunTokens, rdmaArgs: slices.Clone(o.RDMADockerArgs), wsLimits: o.WorkspaceLimits, gpuSamples: o.GPUSamples,
		removals: newNodeRemovals()}
}

// SetPorts sets the node ports new instances are given (a harness's own
// range); an invalid range is ignored.
func (s *Service) SetPorts(r proto.PortRange) {
	if !r.Valid() {
		return
	}
	s.placeMu.Lock()
	s.ports = r
	s.placeMu.Unlock()
}

// notInstalled answers an app name no app is installed under.
func notInstalled(name string) error {
	return messages.NewProductError(messages.ErrorAppNotInstalled, "no app "+name+" is installed", map[string]any{"app": name})
}

// instanceNotFound answers an instance ID or name no instance has.
func instanceNotFound(id string) error {
	return messages.NewProductError(messages.ErrorAppInstanceNotFound, "no app instance "+id, map[string]any{"id": id})
}

// instance loads the instance every per-instance operation acts on. It is
// the one place an instance is looked up for a caller, so a scope (a
// project, a tenant) would be checked here.
func (s *Service) instance(id string) (approw.Instance, error) {
	if !proto.ValidAppID(id) {
		return approw.Instance{}, instanceNotFound(id)
	}
	row, err := s.store.AppInstanceByID(id)
	if errors.Is(err, approw.ErrNotFound) {
		return approw.Instance{}, instanceNotFound(id)
	}
	return row, err
}

// storeErr answers a missing instance as APP_INSTANCE_NOT_FOUND.
func storeErr(id string, err error) error {
	if errors.Is(err, approw.ErrNotFound) {
		return instanceNotFound(id)
	}
	return err
}
