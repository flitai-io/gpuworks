package messages

// Codes of apps' permissions, of the platform API apps call for their own
// job runs, and of job runs' groups, card rules and results
// (docs/how-to/run-apps.md). Raised by package apps and the platform API
// handler, answered with the management API's error body.
const (
	// ErrorAppGrantsMissing: app {app} declares risky capabilities the
	// import did not grant ({missing}, comma-separated; the response lists
	// them under "missing"). Grant them, or drop them from the file.
	ErrorAppGrantsMissing = "APP_GRANTS_MISSING"
	// ErrorAppGrantInvalid: {capability} cannot be granted ({reason}:
	// unknown, not a capability; undeclared, the file does not ask for it).
	ErrorAppGrantInvalid = "APP_GRANT_INVALID"
	// ErrorAppGrantMissing: app {app} declares {capability} but was not
	// granted it, so the platform refuses what needs it. Import the app
	// again and grant it.
	ErrorAppGrantMissing = "APP_GRANT_MISSING"

	// ErrorAppPlatformTokenInvalid: the request to the platform API carries
	// no valid platform token of the instance whose endpoint it came
	// through.
	ErrorAppPlatformTokenInvalid = "APP_PLATFORM_TOKEN_INVALID"
	// ErrorAppPlatformNotPermitted: instance {name} does not declare
	// x-gpuworks.platform: [jobs].
	ErrorAppPlatformNotPermitted = "APP_PLATFORM_NOT_PERMITTED"
	// ErrorAppPlatformBusy: instance {name} calls the platform API faster
	// than {rate} requests a second; retry shortly.
	ErrorAppPlatformBusy = "APP_PLATFORM_BUSY"
	// ErrorAppPlatformRunsLimit: instance {name} already has {limit} runs it
	// started through the platform API that have not ended.
	ErrorAppPlatformRunsLimit = "APP_PLATFORM_RUNS_LIMIT"
	// ErrorAppOnBehalfOfInvalid: the X-GPUWorks-On-Behalf-Of header is not
	// an identity the platform signed for this instance within {minutes}
	// minutes ({reason}: signature, expired, instance, subject).
	ErrorAppOnBehalfOfInvalid = "APP_ON_BEHALF_OF_INVALID"

	// ErrorAppJobCardsShort: node {node} has {idle} idle cards the job can
	// use where the run needs {want} (with {rank} for a rank of a run over
	// several nodes).
	ErrorAppJobCardsShort = "APP_JOB_CARDS_SHORT"
	// ErrorAppJobCardIneligible: card {gpu_index} of node {node} cannot run
	// the job ({reason}: vendor, not of a vendor the job runs on; memory,
	// less memory than it needs).
	ErrorAppJobCardIneligible = "APP_JOB_CARD_INELIGIBLE"
	// ErrorAppJobGroupInvalid: {group} is not a run group name (a
	// lowercase letter or digit, then up to 62 lowercase letters, digits,
	// hyphens or underscores).
	ErrorAppJobGroupInvalid = "APP_JOB_GROUP_INVALID"
	// ErrorAppJobGroupNotFound: instance {id} has no run in group {group}.
	ErrorAppJobGroupNotFound = "APP_JOB_GROUP_NOT_FOUND"
	// WarningAppJobResultInvalid: rank {rank} of the run wrote a result
	// file the platform did not take ({reason}: too_large, json, schema,
	// unreadable; {path}, the field at fault for schema). The run's verdict
	// is still its exit code.
	WarningAppJobResultInvalid = "APP_JOB_RESULT_INVALID"

	// ErrorAppPlatformModelsNotPermitted: instance {name} does not declare
	// x-gpuworks.platform: [models] on the service that called.
	ErrorAppPlatformModelsNotPermitted = "APP_PLATFORM_MODELS_NOT_PERMITTED"
	// ErrorAppModelSourceInvalid: source path {path} is not a directory of
	// the instance's data ({reason}: empty, absolute, outside, base,
	// no_data, no_node: no node that holds the data is online).
	ErrorAppModelSourceInvalid = "APP_MODEL_SOURCE_INVALID"
	// ErrorAppModelRejected: the node does not take {path} as a model
	// directory ({reason}: outside, a link leads out of the data
	// directory; invalid, the directory is not one complete model;
	// unavailable, the node could not be asked). The node's words are the
	// message.
	ErrorAppModelRejected = "APP_MODEL_REJECTED"
	// ErrorAppModelNotFound: instance {name} registered no model {id}.
	ErrorAppModelNotFound = "APP_MODEL_NOT_FOUND"
	// ErrorAppModelInUse: model {id} is named by {count} deployments;
	// delete them first.
	ErrorAppModelInUse = "APP_MODEL_IN_USE"
)
