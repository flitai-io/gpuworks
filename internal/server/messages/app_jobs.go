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
	// ErrorAppJobWaitInvalid: wait.timeout_seconds {given} is not from
	// {min} to {max}.
	ErrorAppJobWaitInvalid = "APP_JOB_WAIT_INVALID"
	// ErrorAppJobWaitLimit: {limit} runs already wait for cards ({scope}:
	// instance or platform); this one would wait and is refused.
	ErrorAppJobWaitLimit = "APP_JOB_WAIT_LIMIT"
	// ErrorAppJobModelNotFound: model parameter {param} names model
	// {model}, which does not exist.
	ErrorAppJobModelNotFound = "APP_JOB_MODEL_NOT_FOUND"
	// ErrorAppJobModelNotPresent: node {node} cannot read model {model} of
	// parameter {param} ({reason}: the model store's location reason; the
	// administrator downloads or copies the model there first).
	ErrorAppJobModelNotPresent = "APP_JOB_MODEL_NOT_PRESENT"
	// ErrorAppJobRunNotFound: no job run {id}.
	ErrorAppJobRunNotFound = "APP_JOB_RUN_NOT_FOUND"
	// ErrorAppJobRunActive: job run {id} has not ended; cancel it before
	// deleting it.
	ErrorAppJobRunActive = "APP_JOB_RUN_ACTIVE"
	// ErrorAppInstanceHasActiveRuns: instance {id} has job runs that have
	// not ended; cancel them before deleting it.
	ErrorAppInstanceHasActiveRuns = "APP_INSTANCE_HAS_ACTIVE_RUNS"
	// ErrorAppJobRanksInvalid: the ranks of a run are not what the job
	// takes ({reason}: count, with {min}, {max} and {given}: the job runs
	// on min to max nodes; duplicate_node, with {node}: two ranks on one
	// node; both_forms: node_uuid or gpu_indexes given beside ranks).
	ErrorAppJobRanksInvalid = "APP_JOB_RANKS_INVALID"
	// ErrorAppJobRankGPUsMismatch: rank {rank} names {given} cards where
	// rank 0 names {want}; every rank of a run holds as many cards.
	ErrorAppJobRankGPUsMismatch = "APP_JOB_RANK_GPUS_MISMATCH"
	// ErrorAppJobComputeGroup: the nodes of a multi-node run share no
	// network that may carry their compute traffic ({reason}: none, mixed
	// or mismatch; {node}, {other}, {network}, {expected} as the network
	// API words them).
	ErrorAppJobComputeGroup = "APP_JOB_COMPUTE_GROUP"
	// ErrorAppJobMultiNodeVendor: node {node} has {vendor} cards, whose
	// runs do not span nodes yet.
	ErrorAppJobMultiNodeVendor = "APP_JOB_MULTI_NODE_VENDOR"
	// ErrorAppJobRankNotFound: job run {id} has no rank {rank}.
	ErrorAppJobRankNotFound = "APP_JOB_RANK_NOT_FOUND"
)
