package messages

// Codes of job runs (docs/how-to/run-apps.md): why a run of an app's job
// could not be started, listed or acted on. Raised by package apps, answered
// by the api layer. How a run ended is proto.ErrorAppJob*.
const (
	// ErrorAppJobNotFound: app {app} has no job {job}.
	ErrorAppJobNotFound = "APP_JOB_NOT_FOUND"
	// ErrorAppJobParamsInvalid: the parameters have {count} problems; the
	// response lists each under "problems" with its path (params.NAME) and
	// its appspec code (APP_PARAM_*).
	ErrorAppJobParamsInvalid = "APP_JOB_PARAMS_INVALID"
	// ErrorAppJobGPUsInvalid: the run names {given} cards where the job
	// needs at least {min}, or names a card twice or a negative index.
	ErrorAppJobGPUsInvalid = "APP_JOB_GPUS_INVALID"
	// ErrorAppJobNodeIneligible: node {node} cannot run the job for this
	// instance ({reason}: missing, offline, agent, storage, local).
	ErrorAppJobNodeIneligible = "APP_JOB_NODE_INELIGIBLE"
	// ErrorAppJobCardBusy: card {gpu_index} of node {node} is not idle
	// ({reason}: missing, unusable, foreign, instance, job).
	ErrorAppJobCardBusy = "APP_JOB_CARD_BUSY"
	// ErrorAppJobGatewayUnsupported: job {job} asks for gateway access,
	// which runs of a job do not get yet.
	ErrorAppJobGatewayUnsupported = "APP_JOB_GATEWAY_UNSUPPORTED"
	// ErrorAppJobRunNotFound: no job run {id}.
	ErrorAppJobRunNotFound = "APP_JOB_RUN_NOT_FOUND"
	// ErrorAppJobRunActive: job run {id} has not ended; cancel it before
	// deleting it.
	ErrorAppJobRunActive = "APP_JOB_RUN_ACTIVE"
	// ErrorAppInstanceHasActiveRuns: instance {id} has job runs that have
	// not ended; cancel them before deleting it.
	ErrorAppInstanceHasActiveRuns = "APP_INSTANCE_HAS_ACTIVE_RUNS"
)
