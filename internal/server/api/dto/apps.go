package dto

import "time"

// Apps (docs/how-to/run-apps.md): the apps installed on the server and the
// instances created from them.

// AppText is an app's string in both console languages; the client picks.
type AppText struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

// AppImportRequest installs an app from its compose file, or replaces the
// imported app of the same name. Grants are the capabilities the
// administrator grants it (AppCapability names): every risky capability
// the file declares must be among them, except console_origin, which, not
// granted, gives the app an entry port of its own instead of a path below
// the console's origin. A name the file does not declare, or no capability
// at all, is refused. The app's grants become exactly the risky ones
// granted. Force installs a version below one whose data refuses a
// downgrade; Instance moves that instance alone to the file (an app whose
// data is shared across versions).
type AppImportRequest struct {
	Compose string   `json:"compose"`
	Grants  []string `json:"grants"`
	// StorageMounts, when given, replaces the storage paths the app's
	// workspaces may mount (omitted: kept; [] none).
	StorageMounts *[]AppStorageMountGrant `json:"storage_mounts,omitempty"`
	Force         bool                    `json:"force"`
	Instance      string                  `json:"instance"`
	// Actor is the account that asks, for the audit line a forced
	// downgrade writes; the server sets it, it is never read from the wire.
	Actor string `json:"-"`
}

// AppGrantsRequest replaces what an installed imported app is granted:
// the risky capabilities by name, as an import's grants ([] for none).
type AppGrantsRequest struct {
	Grants []string `json:"grants"`
	// StorageMounts, when given, replaces the storage paths the app's
	// workspaces may mount (omitted: kept; [] none).
	StorageMounts *[]AppStorageMountGrant `json:"storage_mounts,omitempty"`
}

// AppImportPreviewRequest asks what importing Compose would do, or
// installing Version of App from Repository (Compose empty; an empty
// Version is the newest); Instance asks for that instance alone.
type AppImportPreviewRequest struct {
	Compose    string `json:"compose"`
	Repository string `json:"repository"`
	App        string `json:"app"`
	Version    string `json:"version"`
	Instance   string `json:"instance"`
}

// AppCapability is one capability an app file declares: Risky ones need an
// administrator's grant at import; Granted says the installed app of that
// name holds it now (false for an app not installed; always true for an
// informational one, which needs no grant). The console words each name.
type AppCapability struct {
	Name    string `json:"name"`
	Risky   bool   `json:"risky"`
	Granted bool   `json:"granted"`
}

// AppImportPreview is what importing a file would do; nothing is changed.
// Valid is false when the file has Problems (the import's, the same
// shape); App, Capabilities and Changes are then empty.
type AppImportPreview struct {
	Valid        bool             `json:"valid"`
	Problems     []AppProblem     `json:"problems"`
	App          AppPreviewApp    `json:"app"`
	Capabilities []AppCapability  `json:"capabilities"`
	Changes      AppImportChanges `json:"changes"`
}

// AppPreviewApp is the app a previewed file names, with its version (""
// for none), what it requires of the platform ("" for nothing) and, for a
// version a repository offers, its changelog (null for a file).
type AppPreviewApp struct {
	Name        string   `json:"name"`
	Title       AppText  `json:"title"`
	Description AppText  `json:"description"`
	Version     string   `json:"version"`
	Requires    string   `json:"requires"`
	Changelog   *AppText `json:"changelog"`
}

// AppImportChanges is what an import would change: New for an app not
// installed; Unchanged when the file is the one installed;
// CapabilitiesAdded the risky capabilities the file declares that the
// installed app does not hold (every risky one for a new app); Instances
// what would happen to each existing instance.
//
// Version is the change of the app's version (null for an app not
// installed).
type AppImportChanges struct {
	New               bool                      `json:"new"`
	Unchanged         bool                      `json:"unchanged"`
	Version           *AppVersionChange         `json:"version"`
	CapabilitiesAdded []string                  `json:"capabilities_added"`
	Instances         []AppImportInstanceEffect `json:"instances"`
}

// AppImportInstanceEffect is what an import would do to one instance:
// "restart" (new content: its container is recreated, with the ports the
// content needs), "none", or "blocked" (it lacks what the content needs and
// the platform cannot supply: Lacks, e.g. "storage"; the import would be
// refused).
type AppImportInstanceEffect struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Effect string   `json:"effect"`
	Lacks  []string `json:"lacks"`
}

// AppProblem is one problem of an app file: Path is where in the file
// (services.web.environment.FOO; "" for the file), Line and Column its
// position (0 when unknown), Code its stable code, Params the values the
// message is built from and Message the English text.
type AppProblem struct {
	Path    string            `json:"path"`
	Line    int               `json:"line"`
	Column  int               `json:"column"`
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Message string            `json:"message"`
}

// AppImportResult is an import's outcome: the app as installed, whether it
// was new, and how many instances get a new container from the new content.
type AppImportResult struct {
	App       AppCatalogEntry `json:"app"`
	Created   bool            `json:"created"`
	Recreated int             `json:"recreated"`
	// RecreatedInstances are the instances given a new generation, by
	// name ([] when none): their containers are recreated from the new
	// content, each with the ports the import gave it.
	RecreatedInstances []AppImportInstance `json:"recreated_instances"`
	// Notice says, by code, what the import did when that is not plain
	// (APP_IMPORT_UNCHANGED: the file is the one installed; nothing was
	// replaced or restarted); null otherwise.
	Notice *AppImportNotice `json:"notice"`
	// RestartInstances are the instances a restart would recreate when the
	// file was unchanged - every instance of the app that runs a container
	// - so an image rebuilt under the same tag reaches them; [] otherwise
	// (Assigned is always []).
	RestartInstances []AppImportInstance `json:"restart_instances"`
	// UngrantedWorkspaces are the app's workspaces with a storage mount
	// the storage mount grants the request gave no longer allow (a narrower
	// or removed grant): each keeps running if it runs, and a start of it
	// is refused (WORKSPACE_MOUNT_REVOKED) until it is recreated without
	// the mount or the grant is given again. Present only on a request that
	// replaced the storage mount grants and only when there are any.
	UngrantedWorkspaces []AppUngrantedWorkspace `json:"ungranted_workspaces,omitempty"`
}

// AppUngrantedWorkspace is a workspace whose storage mount Target the
// app's storage mount grants no longer allow, and why (Reason:
// not_granted, read_only or path_reserved, WORKSPACE_MOUNT_REVOKED's).
type AppUngrantedWorkspace struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	InstanceID   string `json:"instance_id"`
	InstanceName string `json:"instance_name"`
	Target       string `json:"target"`
	Reason       string `json:"reason"`
}

// AppImportNotice is a stable code with the values its text is built from
// (app; instances, how many the app has) and the English fallback.
type AppImportNotice struct {
	Code    string            `json:"code"`
	Params  map[string]string `json:"params"`
	Message string            `json:"message"`
}

// AppImportInstance is an instance an import gave a new generation.
// Assigned are the ports of its node the import gave it because the new
// content needs them (web_port, endpoint_port: the node-local endpoint for
// deployed models and calls to other apps), [] when none.
type AppImportInstance struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Assigned []string `json:"assigned"`
}

// AppInstanceLack is an instance a refused import lists: what the new
// content needs that the instance lacks and the platform cannot supply by
// itself (storage: the app now keeps data, and the instance was created
// without a storage).
type AppInstanceLack struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Lacks []string `json:"lacks"`
}

// AppCatalogEntry is one installed app. Source is "builtin" (preinstalled
// from the index embedded in the server) or "imported". Removable is
// deprecated and always true: every app can be uninstalled once it has no
// instances (a built-in one is then not installed again at the next start). Resident says it has
// a resident service; an app with only jobs gets instances too, which run
// no container and hold the data its jobs use;
// EntryMode is how its web interface is reached: "path" (below the console's
// origin), "port" (an entry port of its own) or "none". Gateway, Sandbox
// ("docker" or "") and Data are what its resident service asks of the
// platform; Data is null for an app that keeps no data. Views are its web
// interfaces, the first the default ([] for one or none). Jobs are its
// run-to-completion services with their parameters, the form a job is run
// with. Instances counts its instances. Capabilities are what its file
// declares and whether each is granted; Trusted is deprecated, kept for
// earlier clients: it says console_origin is granted.
type AppCatalogEntry struct {
	Name         string          `json:"name"`
	Title        AppText         `json:"title"`
	Description  AppText         `json:"description"`
	Source       string          `json:"source"`
	Capabilities []AppCapability `json:"capabilities"`
	// Deprecated: read capabilities (console_origin granted).
	Trusted   bool            `json:"trusted"`
	Resident  bool            `json:"resident"`
	EntryMode string          `json:"entry_mode"`
	Gateway   bool            `json:"gateway"`
	Sandbox   string          `json:"sandbox"`
	Data      *AppCatalogData `json:"data"`
	Views     []AppWebView    `json:"views"`
	Jobs      []AppJob        `json:"jobs"`
	// APIs are the HTTP APIs its resident service offers other apps through
	// the platform, Pages the pages the console opens with parameters, Calls
	// whether it calls other apps (docs/reference/app-format.md); [] and
	// false when it declares none.
	APIs  []AppAPI  `json:"apis"`
	Pages []AppPage `json:"pages"`
	Calls bool      `json:"calls"`
	// StorageMounts are the storage paths an administrator lets the app's
	// workspaces mount ([] for none; ADR 0153).
	StorageMounts []AppStorageMountGrant `json:"storage_mounts"`
	// GrantsEditable says an administrator may change which risky
	// capabilities the app is granted (an imported app that declares one;
	// a built-in app keeps those the platform granted it), StorageMountsEditable that
	// they may change its storage mounts (an app of either source that
	// declares platform.workspaces). PUT .../grants accepts the editable
	// parts; the console offers changing permissions when either is true.
	GrantsEditable        bool `json:"grants_editable"`
	StorageMountsEditable bool `json:"storage_mounts_editable"`
	Instances             int  `json:"instances"`
	Removable             bool `json:"removable"`
	// Version is its current version ("" when the file names none), Origin
	// and Repository where that version came from (builtin, index or
	// import; the repository of an index version), VersionsKept how many
	// versions it keeps (the current one among them), UpdateAvailable the
	// newest installable version above it that its repositories offer
	// (null when none).
	Version         string     `json:"version"`
	Origin          string     `json:"origin"`
	Repository      string     `json:"repository"`
	VersionsKept    int        `json:"versions_kept"`
	UpdateAvailable *AppUpdate `json:"update_available"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// AppAPI is one API an app offers: every request below Path with one of
// Methods is forwarded to it (Methods lists every method the API takes,
// all of them when the file names none).
type AppAPI struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Methods     []string `json:"methods"`
	Title       AppText  `json:"title"`
	Description AppText  `json:"description"`
}

// AppPage is one page of an app's web interface that opens with
// parameters: Path below its entry, Params as the query (declared as job
// parameters are).
type AppPage struct {
	Key         string        `json:"key"`
	Path        string        `json:"path"`
	Title       AppText       `json:"title"`
	Description AppText       `json:"description"`
	Params      []AppJobParam `json:"params"`
}

// AppDirectoryEntry is one instance an app may address
// (GET ${GPUWORKS_APPS_URL}/): its name (what a call addresses), app and
// state, whether it runs now, the APIs it offers and the pages it opens,
// and OpenURL, the console address of its default view (append nothing) —
// each page has its own, to which its parameters are added as the query.
type AppDirectoryEntry struct {
	Name    string             `json:"name"`
	App     string             `json:"app"`
	State   string             `json:"state"`
	Running bool               `json:"running"`
	APIs    []AppDirectoryAPI  `json:"apis"`
	Pages   []AppDirectoryPage `json:"pages"`
	OpenURL string             `json:"open_url"`
}

// AppDirectoryAPI is an API as a caller addresses it: below Path, with
// one of Methods; Title and Description are what its app says it is and
// how it is called (empty texts when the app wrote no description).
type AppDirectoryAPI struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	Methods     []string `json:"methods"`
	Title       AppText  `json:"title"`
	Description AppText  `json:"description"`
}

// AppDirectoryPage is a page as a caller links to it: OpenURL with the
// parameters named in Params as its query.
type AppDirectoryPage struct {
	Key     string   `json:"key"`
	Title   AppText  `json:"title"`
	Params  []string `json:"params"`
	OpenURL string   `json:"open_url"`
}

// AppPageOpen is where the console opens a declared page of an instance:
// Path (the page's path) with Query (its checked parameters, encoded) below
// the instance's entry. Instance says how it is entered and whether it
// runs.
type AppPageOpen struct {
	Instance AppInstance `json:"instance"`
	Page     string      `json:"page"`
	Title    AppText     `json:"title"`
	Path     string      `json:"path"`
	Query    string      `json:"query"`
}

// AppCatalogData is where an app keeps its data: Prefer is "shared" or
// "local"; AllowLocal lets a local storage hold it (the instance is then
// bound to one node).
type AppCatalogData struct {
	Prefer     string `json:"prefer"`
	AllowLocal bool   `json:"allow_local"`
}

// AppWebView is one interface of a web app: Path is an absolute path below
// the app's entry, Key what the console remembers a choice by.
type AppWebView struct {
	Key   string  `json:"key"`
	Path  string  `json:"path"`
	Label AppText `json:"label"`
}

// AppJob is one job of an app: GPUs is how many cards a run holds (0 for a
// CPU-only job), Params the parameters a run takes.
//
// GPUVendors are the accelerator vendors whose cards it runs on ([]: any),
// GPUMinMemoryGiB the least memory each of its cards must have (0: none);
// Privileged says its container runs privileged.
type AppJob struct {
	Name            string        `json:"name"`
	Title           AppText       `json:"title"`
	Description     AppText       `json:"description"`
	GPUs            int           `json:"gpus"`
	GPUVendors      []string      `json:"gpu_vendors"`
	GPUMinMemoryGiB int           `json:"gpu_min_memory_gib"`
	Privileged      bool          `json:"privileged"`
	Params          []AppJobParam `json:"params"`
	// CancelGraceSeconds is the job's time between SIGTERM and SIGKILL
	// when a run is canceled (its declared cancel_grace_seconds, else the
	// default). RDMA says its containers get the node's RDMA devices.
	// Gateway, Calls and Platform are what its runs reach through their
	// node endpoint: the inference gateway, other apps' APIs, and these
	// platform APIs (jobs, models; [] for none).
	CancelGraceSeconds int      `json:"cancel_grace_seconds"`
	RDMA               bool     `json:"rdma"`
	Gateway            bool     `json:"gateway"`
	Calls              bool     `json:"calls"`
	Platform           []string `json:"platform"`
}

// AppJobParam is one parameter of a job. Type is string, int, number, bool
// or enum; Default is null when there is none; Min and Max bound a number
// (null when unbounded); Options are an enum's values ([] otherwise).
type AppJobParam struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Default     *string  `json:"default"`
	Required    bool     `json:"required"`
	Title       AppText  `json:"title"`
	Description AppText  `json:"description"`
	Min         *float64 `json:"min"`
	Max         *float64 `json:"max"`
	Options     []string `json:"options"`
}

// AppInstanceCreateRequest creates an instance of an installed app. Name is
// optional: the app's name, then "<app>-2", "-3"... while taken. NodeUUID is
// optional: the server chooses an online node that runs apps. StorageID is
// required for an app that keeps data and refused for one that keeps none.
type AppInstanceCreateRequest struct {
	App       string `json:"app"`
	Name      string `json:"name"`
	NodeUUID  string `json:"node_uuid"`
	StorageID uint   `json:"storage_id"`
}

// AppSandbox is an instance's code sandbox endpoint as its node reported it.
type AppSandbox struct {
	Available   bool   `json:"available"`
	Reason      string `json:"reason"`
	Containers  int    `json:"containers"`
	MemoryBytes int64  `json:"memory_bytes"`
}

// AppInstance is one instance. Desired is running or stopped; State is
// pending (not yet reported for its generation), node_offline, or what its
// node reports (pulling, starting, running, stopped, failed, removing).
// Code is a failure's stable code (APP_IMAGE_PULL_FAILED, ...), "" when
// none; Message its English detail. Progress is the image pull's, 0..1,
// while pulling. Generation increases whenever the container is recreated.
// EntryMode is its app's (see AppCatalogEntry). EntryPath is where it is
// opened in entry mode path (/app/<name>/), "" in any other mode; EntryPort
// is the server port it is opened on in entry mode port, 0 while it has
// none (the server has no entry ports, or all are taken): it then has no web
// entry. WebPort and GatewayPort are its ports on its node's loopback
// (0: none). State jobs_only is an instance of an app with only jobs: it
// runs no container and is where its jobs run against. Actions are what an
// administrator may do with it now, computed by the server: open (it has a
// web entry), start or stop (by what it is meant to be), restart, delete,
// run_jobs (its app has jobs).
//
// Step is what a starting instance is doing, as its node reports it:
// creating_container, or awaiting_health (the container runs; the node
// probes it until it answers); "" in any other state. Probe is the health
// probe while Step is awaiting_health and with an APP_UNHEALTHY failure,
// null otherwise.
type AppInstance struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	App         string     `json:"app"`
	Title       AppText    `json:"title"`
	NodeUUID    string     `json:"node_uuid"`
	NodeName    string     `json:"node_name"`
	StorageID   uint       `json:"storage_id"`
	StorageName string     `json:"storage_name"`
	StorageType string     `json:"storage_type"`
	Desired     string     `json:"desired"`
	State       string     `json:"state"`
	Code        string     `json:"code"`
	Message     string     `json:"message"`
	Step        string     `json:"step"`
	Probe       *AppProbe  `json:"probe"`
	Progress    float64    `json:"progress"`
	Generation  int64      `json:"generation"`
	EntryMode   string     `json:"entry_mode"`
	EntryPort   int        `json:"entry_port"`
	EntryPath   string     `json:"entry_path"`
	WebPort     int        `json:"web_port"`
	GatewayPort int        `json:"gateway_port"`
	Sandbox     AppSandbox `json:"sandbox"`
	Actions     []string   `json:"actions"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// AppProbe is an instance's health probe: what it asks and what it last
// saw. Port is the web port on the node's loopback and Path the health path,
// both asked at the root of the port, without an identity ("" Path: the port
// accepting a connection is healthy). Status is the HTTP status of the last
// answer (0: none yet, or no answer); Error the class of the connection
// error when there was no answer (connection_refused, connection_reset,
// timeout, other; "" otherwise). Hint is the server's reading of what it
// saw, for the app's developer: identity (401 or 403: the health path asks
// for an identity the probe never sends), base_path (404: the health path is
// answered only below the base path), listen (refused: nothing listens on
// the web port of the node's loopback), slow (no answer in time), "" when it
// has none.
type AppProbe struct {
	Port   int    `json:"port"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	Error  string `json:"error"`
	Hint   string `json:"hint"`
}

// AppAccess is how the app reaches deployed models: the gateway address
// inside its container and its key, masked (reveal it with
// POST /app-instances/{id}/gateway-key/reveal).
type AppAccess struct {
	GatewayURL       string `json:"gateway_url"`
	GatewayKeyMasked string `json:"gateway_key_masked"`
}

// AppDataDir is one storage directory bound into the instance's container:
// Path relative to the storage root, Mount the path inside the container,
// Label what it is for (null when the app does not say).
type AppDataDir struct {
	Path     string   `json:"path"`
	Mount    string   `json:"mount"`
	ReadOnly bool     `json:"read_only"`
	Label    *AppText `json:"label"`
}

// AppInstanceDetail is an instance with its access to deployed models
// (null for an app without gateway access) and its data directories, parents
// first ([] for an app that keeps no data).
type AppInstanceDetail struct {
	AppInstance
	Access   *AppAccess   `json:"access"`
	DataDirs []AppDataDir `json:"data_dirs"`
}

// AppTicket opens an instance's web interface in entry mode port: URL is its
// entry port on the console's host, carrying a one-time ticket valid for a
// minute.
type AppTicket struct {
	URL       string `json:"url"`
	EntryPort int    `json:"entry_port"`
}

// AppGatewayKey is an instance's gateway key in clear.
type AppGatewayKey struct {
	Key string `json:"key"`
}
