package messages

// Codes of apps (docs/how-to/run-apps.md): why an app could not be installed
// or deleted, and why an app instance could not be created or acted on.
// Raised by package apps, answered by the api layer. What a node reports
// about a running instance is proto.ErrorApp*.
const (
	// ErrorAppFileInvalid: the app's compose file has {count} problems; the
	// response lists each with its path and code.
	ErrorAppFileInvalid = "APP_FILE_INVALID"
	// ErrorAppNotInstalled: no app {app} is installed.
	ErrorAppNotInstalled = "APP_NOT_INSTALLED"
	// ErrorAppBuiltin: {app} ships with the server; it cannot be replaced or
	// deleted, only an app of another name imported.
	ErrorAppBuiltin = "APP_BUILTIN"
	// ErrorAppBuiltinGrantsFixed: {app} is built in: the permissions the
	// platform granted it cannot be changed; only the storage paths its
	// workspaces may mount can.
	ErrorAppBuiltinGrantsFixed = "APP_BUILTIN_GRANTS_FIXED"
	// ErrorAppInUse: {app} still has {instances} instances; delete them
	// first.
	ErrorAppInUse = "APP_IN_USE"
	// ErrorAppJobsOnly: {app} has only jobs and no resident service, so it
	// has no instance to create.
	ErrorAppJobsOnly = "APP_JOBS_ONLY"
	// ErrorAppInstanceNotFound: no app instance {id}.
	ErrorAppInstanceNotFound = "APP_INSTANCE_NOT_FOUND"
	// ErrorAppInstanceNameInvalid: {name} is not an instance name (a
	// lowercase letter, then up to 39 lowercase letters, digits or hyphens).
	ErrorAppInstanceNameInvalid = "APP_INSTANCE_NAME_INVALID"
	// ErrorAppInstanceNameTaken: another instance is named {name}.
	ErrorAppInstanceNameTaken = "APP_INSTANCE_NAME_TAKEN"
	// ErrorAppStorageUnavailable: storage {storage} cannot hold {app}'s data
	// ({reason}: required, missing, disabled, or local while the app needs a
	// shared one); or a storage was given to an app that keeps no data
	// (unused).
	ErrorAppStorageUnavailable = "APP_STORAGE_UNAVAILABLE"
	// ErrorAppNoEligibleNode: no online node that runs apps has storage
	// {storage} ready and writable (0: the app keeps no data).
	ErrorAppNoEligibleNode = "APP_NO_ELIGIBLE_NODE"
	// ErrorAppNodeUnsupported: node {node} cannot run the app ({reason}:
	// missing, offline, agent (it does not run apps), storage (not ready or
	// not writable there)).
	ErrorAppNodeUnsupported = "APP_NODE_UNSUPPORTED"
	// ErrorAppPortsExhausted: node {node} has no free ports in {start}-{end}.
	ErrorAppPortsExhausted = "APP_PORTS_EXHAUSTED"
	// ErrorAppSpecUnresolved: the instance's app file could not be resolved
	// into what its node runs ({count} problems, the first {first}); set as
	// the instance's state by the server.
	ErrorAppSpecUnresolved = "APP_SPEC_UNRESOLVED"
	// ErrorAppEntryNotPort: instance {name} is not opened on an entry port;
	// its entry mode is {mode} (path: open /app/<name>/; none: it has no web
	// interface).
	ErrorAppEntryNotPort = "APP_ENTRY_NOT_PORT"
	// ErrorAppEntryNotConfigured: the server has no app entry ports
	// (apps_listen in server.yaml).
	ErrorAppEntryNotConfigured = "APP_ENTRY_NOT_CONFIGURED"
	// ErrorAppEntryPortsExhausted: every one of the {ports} app entry ports
	// is taken.
	ErrorAppEntryPortsExhausted = "APP_ENTRY_PORTS_EXHAUSTED"
	// ErrorAppEntryBusy: the app entry holds as many unused tickets as it
	// keeps; retry shortly.
	ErrorAppEntryBusy = "APP_ENTRY_BUSY"
	// ErrorAppInstancesLackStorage: the new content of app {app} keeps data
	// (x-gpuworks.data), but {count} of its instances ({instances}, by
	// name) were created without a storage, and only an administrator can
	// choose one: the import is refused and the response lists each
	// instance with what it lacks. Delete and recreate those instances
	// with a storage, or keep the earlier declaration.
	ErrorAppInstancesLackStorage = "APP_INSTANCES_LACK_STORAGE"
	// NoticeAppImportUnchanged: not a failure but what an import did: the
	// file of app {app} is the one installed, so nothing was replaced and
	// none of its {instances} instances was restarted. A node that holds
	// the image's tag does not pull it again; an image rebuilt under the
	// same tag reaches an instance when it is restarted.
	NoticeAppImportUnchanged = "APP_IMPORT_UNCHANGED"
	// ErrorAppInstanceLogsNone: instance {id} has no logs: its container
	// does not exist on its node (not created yet: the image is still being
	// pulled or could not be; or removed: the instance is stopped).
	ErrorAppInstanceLogsNone = "APP_INSTANCE_LOGS_NONE"
	// ErrorAppInstanceLogsUnavailable: the node of instance {id} could not
	// read its logs (no container runtime, the runtime failed).
	ErrorAppInstanceLogsUnavailable = "APP_INSTANCE_LOGS_UNAVAILABLE"
)

// Codes of app versions, indexes and repositories (docs/how-to/run-apps.md
// "Versions"). The index's own codes (APP_INDEX_*: a file that does not
// verify) come from package appindex with their parameters, as
// APP_NEEDS_NEWER_PLATFORM does (appindex.CodeNeedsNewerPlatform, which
// ErrorAppNeedsNewerPlatform names here for the api's statuses).
const (
	// ErrorAppNeedsNewerPlatform: {app} {version} requires platform
	// {requires}; this platform is {platform}.
	ErrorAppNeedsNewerPlatform = "APP_NEEDS_NEWER_PLATFORM"
	// ErrorAppDowngradeRefused: the installed {from} of {app} keeps data
	// that {to}, a lower version, may not read (it declares
	// x-gpuworks.data.downgrade: refused); force the install to go ahead.
	ErrorAppDowngradeRefused = "APP_DOWNGRADE_REFUSED"
	// ErrorAppVersionPinRefused: instance {instance} of {app} cannot move
	// to another version alone ({reason}: data_not_shared, the app's
	// instances share its data directory and it does not declare
	// x-gpuworks.data.shared_across_versions; not_installed, the app is
	// not installed); move the whole app instead.
	ErrorAppVersionPinRefused = "APP_VERSION_PIN_REFUSED"
	// ErrorAppVersionNotKept: {app} keeps no version {version}.
	ErrorAppVersionNotKept = "APP_VERSION_NOT_KEPT"
	// ErrorAppRepositoryNotFound: no app repository {repository}.
	ErrorAppRepositoryNotFound = "APP_REPOSITORY_NOT_FOUND"
	// ErrorAppRepositoryExists: a repository named {repository}, or at its
	// URL, exists.
	ErrorAppRepositoryExists = "APP_REPOSITORY_EXISTS"
	// ErrorAppRepositoryInvalid: the repository's {field} is not usable
	// ({reason}).
	ErrorAppRepositoryInvalid = "APP_REPOSITORY_INVALID"
	// ErrorAppIndexVersionNotFound: repository {repository} offers no
	// {app} {version}.
	ErrorAppIndexVersionNotFound = "APP_INDEX_VERSION_NOT_FOUND"
	// ErrorAppIndexSerialOlder: the index of repository {repository} has
	// serial {serial}, below the {have} the server has: an older index is
	// not taken back.
	ErrorAppIndexSerialOlder = "APP_INDEX_SERIAL_OLDER"
	// ErrorAppRepositoryUnreachable: the repository's {url} did not answer
	// ({detail}: the HTTP status or the transport's error).
	ErrorAppRepositoryUnreachable = "APP_REPOSITORY_UNREACHABLE"
	// ErrorAppRepositoryNotCached: this server holds no copy of repository
	// {repository}'s index (another server refreshed it, or its file was
	// removed); refresh it here.
	ErrorAppRepositoryNotCached = "APP_REPOSITORY_NOT_CACHED"
)

// An app index that does not verify (package appindex, a leaf that cannot
// import this one, raises them with the same codes and parameters; a test in
// package apps holds the two lists together).
const (
	ErrorAppIndexInvalid           = "APP_INDEX_INVALID"            // detail
	ErrorAppIndexFormat            = "APP_INDEX_FORMAT"             // format, want
	ErrorAppIndexAppName           = "APP_INDEX_APP_NAME"           // app
	ErrorAppIndexAppDuplicate      = "APP_INDEX_APP_DUPLICATE"      // app
	ErrorAppIndexAppOrder          = "APP_INDEX_APP_ORDER"          // app
	ErrorAppIndexVersionInvalid    = "APP_INDEX_VERSION_INVALID"    // app, version
	ErrorAppIndexVersionDuplicate  = "APP_INDEX_VERSION_DUPLICATE"  // app, version
	ErrorAppIndexVersionOrder      = "APP_INDEX_VERSION_ORDER"      // app, version
	ErrorAppIndexPath              = "APP_INDEX_PATH"               // path, reason
	ErrorAppIndexChecksum          = "APP_INDEX_CHECKSUM"           // path, want, got
	ErrorAppIndexFileMissing       = "APP_INDEX_FILE_MISSING"       // path
	ErrorAppIndexComposeInvalid    = "APP_INDEX_COMPOSE_INVALID"    // app, version, first, count
	ErrorAppIndexComposeMismatch   = "APP_INDEX_COMPOSE_MISMATCH"   // app, version, field
	ErrorAppIndexSchemaUnsupported = "APP_INDEX_SCHEMA_UNSUPPORTED" // app, version, schema, want
	ErrorAppIndexLimit             = "APP_INDEX_LIMIT"              // what, max
	ErrorAppIndexBundle            = "APP_INDEX_BUNDLE"             // reason, path
)
