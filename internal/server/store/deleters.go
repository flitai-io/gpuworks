package store

// The deletion registry (ADR 0138 decision 7): one row per kind of
// resource, saying how its deletion runs and what it does to every table
// that holds its rows or points at it. Nothing reads it at run time; the
// tests hold the code to it: TestDeleteRegistryCoversEveryTable (every
// table has a fate), TestEveryDeleteFollowsTheRule (each set function runs
// as many statements for forty items as for one, refuses as registered,
// announces only after the commit and rolls back whole) and, in the api
// package, TestEveryDeleteRouteIsOnTheRule (every delete route is a row's).

// deleteForm is how a deletion runs (ADR 0138 decision 2).
type deleteForm string

const (
	// deleteImmediate: one write transaction decides and deletes.
	deleteImmediate deleteForm = "immediate"
	// deleteMarked: a transaction marks the root, its owner deletes the
	// children in chunks and the root last.
	deleteMarked deleteForm = "marked"
	// deleteInternal: no route deletes the resource on its own; it goes only
	// as part of another's deletion, through its set function.
	deleteInternal deleteForm = "internal"
)

// rowFate is what a deletion does to the rows of one table.
type rowFate string

const (
	// rowsDeleted: the rows go in the deletion's transaction.
	rowsDeleted rowFate = "deleted"
	// rowsUnlinked: the rows stay with their reference set to zero.
	rowsUnlinked rowFate = "unlinked"
	// rowsKept: the rows stay, for the reason given.
	rowsKept rowFate = "kept"
	// rowsRefuse: a row here keeps the resource; the deletion is refused
	// with the registered code unless the row goes with it (Cascades).
	rowsRefuse rowFate = "refuse"
)

// tableFate is what one deletion does to the rows of one table that point
// at what it deletes by one column, and why.
type tableFate struct {
	Table string
	// Column points at the deleted resource; empty for the root's own rows.
	Column string
	Fate   rowFate
	Why    string
}

// deleter is one row of the registry.
type deleter struct {
	// Resource names the kind of resource.
	Resource string
	Form     deleteForm
	// SetFunc is the one function that deletes a set of them in a
	// transaction (deleteXsTx); every path deletes through it.
	SetFunc string
	// Cascades are the resources whose set functions it calls.
	Cascades []string
	// Tables are the tables it touches or that point at the resource, by
	// column, the root first.
	Tables []tableFate
	// Refusals are the codes it refuses with.
	Refusals []string
	// Referrers is the referrer rule, in one sentence.
	Referrers string
	// ReapChunk is the most items an internal path deletes in one
	// transaction; zero when no internal path deletes a set of them.
	ReapChunk int
}

// deleters is the registry. A resource is added when its deletion follows
// the rule; until then its tables are on the pending list of
// TestDeleteRegistryCoversEveryTable.
var deleters = []deleter{
	{
		Resource: "node",
		Form:     deleteImmediate,
		SetFunc:  "deleteNodesTx",
		Cascades: []string{"deployment", "instance"},
		Tables: []tableFate{
			{"nodes", "", rowsDeleted, "the root"},
			{"gpus", "node_id", rowsDeleted, "the node's cards"},
			{"card_health_episodes", "node_id", rowsDeleted, "its cards' failure records"},
			{"model_files", "node_id", rowsDeleted, "its copies of models"},
			{"image_nodes", "node_id", rowsDeleted, "its image versions"},
			{"storage_nodes", "node_id", rowsDeleted, "its storage selection"},
			{"storage_node_states", "node_id", rowsDeleted, "its storage reports"},
			{"storage_cache_operations", "node_id", rowsDeleted, "its pending cache work, so no orphan triggers it later"},
			{"provider_bootstrap_tokens", "node_id", rowsDeleted, "the tokens that enrolled it"},
			{"node_ssh_credential", "node_id", rowsDeleted, "its SSH credentials"},
			{"network_attachments", "node_id", rowsDeleted, "its network attachments"},
			{"pstate_node_hold", "node_id", rowsDeleted, "the pushed holds of it, which no owner's push clears once it is gone; the owner's digest is left as it was, which is safe because node ids are never reused"},
			{"pstate_fleet_capacity_keep", "node_id", rowsDeleted, "the pushed capacity keeps of it, likewise"},
			{"pstate_notice_param", "entry", rowsDeleted, "the notice parameters of its holds (kind node_holds, entry its id)"},
			{"slurm_gpu_nodes", "name", rowsDeleted, "its row in its entry's last reported list, by name"},
			{"provider_instances", "node_id", rowsUnlinked, "the cloud instance it was stays its account's until released"},
			{"deleted_nodes", "uuid", rowsKept, "the tombstone the deletion writes: the name the node's history shows"},
			{"deployments", "node_ids", rowsRefuse, "a deployment that names it (node_id or node_ids) keeps it, unless every one is Idle and goes with it"},
			{"model_files", "writer_node_id", rowsKept, "another node's or a shared storage's copy, which names the node that wrote it; the copy is not the node's"},
			{"model_files", "transfer_source_node_id", rowsKept, "a copy made from the node's storage; the copy is not the node's"},
			{"image_nodes", "source_node_id", rowsKept, "an image version another node pulled from it; the version is not the node's"},
			{"instances", "node_id", rowsRefuse, "an instance on it keeps it, unless it is only leaving and goes with it"},
			{"instance_events", "data", rowsKept, "history; retention removes it (RetentionSweep)"},
			{"instance_events", "node_uuid", rowsKept, "history names the node an instance sat on; a deleted node's name is read from deleted_nodes"},
			{"agent_upgrade_items", "node_uuid", rowsKept, "the record of an upgrade run, by node UUID"},
			{"terminal_sessions", "node_uuid", rowsKept, "the record of a terminal session, by node UUID"},
			{"network_test_runs", "nodes", rowsKept, "the record of a network test, which names nodes by UUID"},
			{"profiles", "node_id", rowsKept, "retired calibration rows, removed with their legacy models"},
			{"cloud_hosts", "node_uuid", rowsKept, "the cloud account's host, which the account's sync owns"},
			{"cloud_resource_leases", "node_uuid", rowsKept, "the cloud account's lease, released by the account's operation"},
			{"app_instances", "node_id", rowsRefuse, "an app instance placed on it keeps it, since its data may live there (NODE_DELETE_HAS_APPS)"},
			{"app_workspaces", "node_id", rowsKept, "a workspace keeps its files on the node: the handler refuses the deletion unless forced, and after a forced one the apps service records each workspace as lost on no node (LoseNodeAppWorkspaces); the sweep of lost workspaces deletes the record later"},
			{"app_workspace_ports", "node_id", rowsKept, "a workspace's ports, released when the apps service records the workspace as lost"},
			{"app_job_runs", "node_id", rowsKept, "the record of where a run's rank 0 ran; the apps service ends a run whose node was deleted"},
			{"app_job_run_ranks", "node_id", rowsKept, "the record of where a rank ran, likewise"},
			{"app_job_run_cards", "node_id", rowsKept, "the cards a run held there, the record of where it ran; held ones are released when the apps service ends the run"},
			{"app_job_run_results", "node_id", rowsKept, "a rank's result, the record of where it ran"},
			{"app_job_run_checks", "node_id", rowsKept, "a rank's checks of the node's cards, the record of what it found"},
		},
		Refusals:  []string{"NODE_IN_USE", "NODE_DELETE_HAS_INSTANCES", "CACHE_DELETION_PENDING", "NODE_DELETE_HAS_APPS"},
		Referrers: "deployments that name the node, instances on it that are not only leaving and app instances placed on it refuse it; a cache deletion its agent has not confirmed refuses it",
		ReapChunk: NodeReapChunk,
	},
	{
		Resource: "deployment",
		// Marked deleting first; the controller deletes the row once its
		// instances are stopped.
		Form:     deleteMarked,
		SetFunc:  "deleteDeploymentsTx",
		Cascades: []string{"instance"},
		Tables: []tableFate{
			{"deployments", "", rowsDeleted, "the root"},
			{"deployment_node_requirements", "deployment_id", rowsDeleted, "its node requirements"},
			{"lifecycle_schedules", "deployment_id", rowsDeleted, "its schedules"},
			{"api_key_deployments", "deployment_id", rowsDeleted, "the grants of API keys scoped to it"},
			{"deleted_deployments", "id", rowsKept, "the names the deletion writes, for the usage and statistics it leaves"},
			{"usage_hourly", "deployment_id", rowsKept, "usage history; retention removes it"},
			{"usage_daily", "deployment_id", rowsKept, "usage history; retention removes it"},
			{"model_files", "download_deployment_id", rowsKept, "says which service started or withdrew a download, which a deleted deployment's id still answers"},
			{"benchmark_runs", "deployment_id", rowsKept, "a benchmark's record outlives what it measured"},
		},
		Referrers: "the caller decides whether a deployment may go (its state, the route); the set function deletes the ones it is given",
	},
	{
		Resource: "instance",
		Form:     deleteInternal,
		SetFunc:  "deleteInstancesTx",
		Tables: []tableFate{
			{"instances", "", rowsDeleted, "the root"},
			{"instance_model_files", "instance_id", rowsDeleted, "its model-file reads"},
			{"instance_events", "instance_id", rowsKept, "history, with an INSTANCE_REMOVED event for the cards it held; retention removes it"},
		},
		Referrers: "nothing keeps an instance; its deployment or node decides",
	},
	// The app platform's resources: platform data, no tenant handle.
	{
		Resource: "app",
		Form:     deleteImmediate,
		SetFunc:  "deleteAppsTx",
		Tables: []tableFate{
			{"apps", "", rowsDeleted, "the root"},
			{"app_grants", "app", rowsDeleted, "the risky capabilities an administrator granted it"},
			{"app_storage_mount_grants", "app", rowsDeleted, "the storage paths an administrator allowed its workspaces to mount, so an app installed later under the name is not granted them"},
			{"app_versions", "app", rowsDeleted, "its kept versions"},
			{"app_builtins", "name", rowsKept, "what the server remembers of a built-in app; its removal mark keeps an uninstalled built-in app from being seeded again"},
			{"app_instances", "app", rowsRefuse, "an instance of it keeps it (APP_IN_USE)"},
		},
		Refusals:  []string{"APP_IN_USE"},
		Referrers: "its instances refuse it; one installed from another source than the route's is refused as a conflict, not deleted",
	},
	{
		Resource: "app_repository",
		Form:     deleteImmediate,
		SetFunc:  "deleteAppRepositoriesTx",
		Tables: []tableFate{
			{"app_repositories", "", rowsDeleted, "the root; the official repository is never deleted (not found)"},
			{"app_versions", "repository", rowsKept, "apps installed from it stay installed; their versions name where they came from"},
		},
		Referrers: "nothing keeps an added repository; its verified index bundle on disk is left for the repository service's cleanup",
	},
	{
		Resource: "app_instance",
		Form:     deleteImmediate,
		SetFunc:  "deleteAppInstancesTx",
		Cascades: []string{"app_job_run"},
		Tables: []tableFate{
			{"app_instances", "", rowsDeleted, "the root; its gateway key (api_keys) is revoked, not deleted"},
			{"app_job_runs", "instance_id", rowsDeleted, "its ended runs, through app_job_run's set function"},
			{"app_workspaces", "instance_id", rowsRefuse, "a workspace of it keeps it (APP_INSTANCE_HAS_WORKSPACES)"},
			{"deployments", "app_instance_id", rowsKept, "a deployment an instance created stays, naming its creator"},
		},
		Refusals:  []string{"APP_INSTANCE_HAS_WORKSPACES", "APP_INSTANCE_HAS_ACTIVE_RUNS"},
		Referrers: "its workspaces and its runs that have not ended refuse it; the models and deployments it created stay and name it",
	},
	{
		Resource: "app_job_run",
		Form:     deleteImmediate,
		SetFunc:  "deleteAppJobRunsTx",
		Tables: []tableFate{
			{"app_job_runs", "", rowsDeleted, "the root"},
			{"app_job_run_params", "run_id", rowsDeleted, "its parameters"},
			{"app_job_run_cards", "run_id", rowsDeleted, "the cards its ranks held, the record of where it ran"},
			{"app_job_run_ranks", "run_id", rowsDeleted, "its ranks"},
			{"app_job_run_progress_metrics", "run_id", rowsDeleted, "its ranks' latest progress"},
			{"app_job_run_models", "run_id", rowsDeleted, "the models its parameters named, as its ranks read them"},
			{"app_job_run_results", "run_id", rowsDeleted, "its ranks' result files"},
			{"app_job_run_checks", "run_id", rowsDeleted, "their checks"},
			{"app_job_run_check_values", "run_id", rowsDeleted, "their checks' parameters and metrics"},
		},
		Refusals:  []string{"APP_JOB_RUN_ACTIVE"},
		Referrers: "a run that has not ended refuses it (cancel it first); its instance's retention deletes whole ended groups through the same function; the models it created stay and name it",
	},
	{
		Resource: "app_workspace",
		// Marked deleted first; the rows go when its node reports the
		// container removed, at once when its node is gone.
		Form:    deleteMarked,
		SetFunc: "deleteAppWorkspacesTx",
		Tables: []tableFate{
			{"app_workspaces", "", rowsDeleted, "the root"},
			{"app_workspace_args", "workspace_id", rowsDeleted, "its command, arguments and snapshot exclusions"},
			{"app_workspace_envs", "workspace_id", rowsDeleted, "its environment"},
			{"app_workspace_labels", "workspace_id", rowsDeleted, "its labels"},
			{"app_workspace_mounts", "workspace_id", rowsDeleted, "its mounts; the data on them stays"},
			{"app_workspace_ports", "workspace_id", rowsDeleted, "its ports"},
			{"app_job_run_cards", "run_id", rowsDeleted, "its cards (holder workspace, keyed by its id)"},
		},
		Referrers: "nothing keeps a workspace: the caller decides (its node removed the container, its node is gone, or the record of a lost node ran out); a snapshot image it made stays in the image catalog",
		ReapChunk: appWorkspaceReapChunk,
	},
}

// DeleteResources names the resources in the registry, in order: the
// delete routes name theirs by these (the api package's
// TestEveryDeleteRouteIsOnTheRule).
func DeleteResources() []string {
	out := make([]string, len(deleters))
	for i, d := range deleters {
		out[i] = d.Resource
	}
	return out
}
