// Client for an app's job runs (docs/how-to/run-apps.md, docs/reference/api.md
// "Job runs"): the options the run form is built from, starting a run against
// an instance, an instance's runs and run groups, one run, cancelling and
// deleting it, and its container's logs. Every route is for administrators. The wire types
// mirror the server's DTOs (internal/server/api/dto/app_jobs.go).
import { APIError } from "./apiError";
import { getJSON, localizedResponseError, sendJSON, type CursorPage } from "./api";
import type { AppJob, AppProblem, AppText } from "./appsApi";

/**
 * One idle card of a node the options list: its device index, model and
 * memory. eligible says the job can use it; when it cannot, reason says why
 * (vendor: the job does not run on its vendor; memory: it has too little
 * memory), and "" otherwise. The server decides which cards a run may be
 * given; the form only shows its answer.
 */
export interface AppJobCard {
  index: number;
  name: string;
  memory_bytes: number;
  eligible: boolean;
  reason: "" | "vendor" | "memory" | string;
}

/**
 * One node a run could use. eligible says it may start there now; reason
 * says why not (offline, agent, storage, local, vendor, memory, cards), ""
 * when it can.
 */
export interface AppJobNodeOption {
  node_uuid: string;
  node_name: string;
  eligible: boolean;
  reason: string;
  /** Its idle cards, each with whether the job can use it. */
  cards: AppJobCard[];
  /**
   * For a job that spans nodes: why the node cannot be a rank of a run over
   * several nodes (agent, vendor); "" when it can.
   */
  multi_node_reason: string;
  /** The keys of the network groups it is in (AppJobOptions.network_groups). */
  network_groups: string[];
  /**
   * The model parameters whose chosen model (options asked with model=PARAM:ID)
   * this node cannot read; [] when none, or none was chosen. With any, eligible
   * is false and reason "model".
   */
  missing_models: string[];
  /** A run started with a wait may be placed here (it can take a run now, or lacks only idle cards). */
  wait_eligible: boolean;
}

/** A platform model a form offers for a model parameter. */
export interface AppJobModelRef {
  id: number;
  name: string;
  /** The source ID the model was registered with (e.g. Qwen/Qwen3-0.6B); "" when none. */
  source_id?: string;
}

/**
 * One model parameter of a job: its name, whether it is required, its title,
 * and the models with files ready somewhere (by name, at most 200).
 */
export interface AppJobModelParam {
  param: string;
  required: boolean;
  title: AppText;
  models: AppJobModelRef[];
}

/**
 * The bounds of a run's wait: the longest wait in seconds, the wait a form
 * starts with, how many runs may
 * wait per instance and on the platform, and how many wait now on each.
 */
export interface AppJobWaitLimits {
  max_timeout_seconds: number;
  /** The wait a form starts with when the user ticks it. */
  default_timeout_seconds: number;
  max_per_instance: number;
  max_platform: number;
  waiting_instance: number;
  waiting_platform: number;
  /** The caps reached now (instance, platform); [] when a run may wait. */
  full: string[];
}

/**
 * A set of nodes that can run a job over several nodes together: the nodes
 * of one compute network (network-<id>), or the nodes whose management
 * network may carry compute traffic (management).
 */
export interface AppJobNetworkGroup {
  key: string;
  network_name: string;
  network_type: string;
}

/** What the run form needs, computed by the server. */
export interface AppJobOptions {
  job: AppJob;
  /** How many cards a run (each rank) holds at least. */
  gpus_min: number;
  /** A run may hold no card (minimum 0): the form offers cards to pick, none required. */
  gpus_optional: boolean;
  /** The cards the form starts with: every idle card of the node (all_idle), or none picked (none: cards optional). */
  gpus_default: "all_idle" | "none";
  /** How many nodes a run may span (1 and 1 for a single-node job). */
  nodes_min: number;
  nodes_max: number;
  /** The groups a run over several nodes takes all its nodes from ([] for a single-node job). */
  network_groups: AppJobNetworkGroup[];
  nodes: AppJobNodeOption[];
  /** The job's model parameters with the models a run may pick ([] for none). */
  model_params: AppJobModelParam[];
  /** How long a run may wait for its cards and how many wait now. */
  wait: AppJobWaitLimits;
  /** The job's time between SIGTERM and SIGKILL when a run is canceled. */
  cancel_grace_seconds: number;
}

/** How long a run may wait for its cards (1..wait.max_timeout_seconds). */
export interface AppJobRunWait {
  timeout_seconds: number;
}

/**
 * Which cards of a node a run gets, by a rule the server applies when the
 * run starts: every idle card of the node the job can use, or that many of
 * them. equalize (all_idle only, for a run over several nodes) trims every
 * rank to the smallest count instead of refusing different counts.
 */
export type AppJobGPURule = { rule: "all_idle"; equalize?: boolean } | { rule: "count"; count: number };

/**
 * Where one rank of a run over several nodes goes: its node and the cards it
 * holds, as a rule (gpus) or as the idle cards' indexes (gpu_indexes).
 */
export interface AppJobRankPlacement {
  node_uuid: string;
  gpu_indexes?: number[];
  gpus?: AppJobGPURule;
}

export interface AppJobRunCreateRequest {
  job: string;
  /** By name; a parameter left out takes its default. */
  params: Record<string, string>;
  /** "" for the instance's own node. */
  node_uuid: string;
  /** Idle cards of that node (at least the job's gpus; [] for a CPU-only job), or a rule instead (gpus); never both. */
  gpu_indexes?: number[];
  gpus?: AppJobGPURule;
  /**
   * A run over several nodes instead of node_uuid and the cards (then "" and
   * []): rank i (0 the master) on ranks[i]; every rank as many cards as
   * rank 0.
   */
  ranks?: AppJobRankPlacement[];
  /** The run group the run belongs to ([a-z0-9][a-z0-9_-]{0,62}); optional. */
  group?: string;
  /**
   * Wait for busy cards up to timeout_seconds (state waiting, holding
   * nothing) instead of being refused; optional.
   */
  wait?: AppJobRunWait;
}

/** How a run failed: a stable code, the values its text is built from, the English detail. */
export interface AppJobRunFailure {
  code: string;
  params: Record<string, string>;
  message: string;
}

/**
 * One rank of a run: its node and cards, its state (a run's states, and
 * ready: pulled and waiting for the other ranks), its exit code (null until
 * its container exited) and its failure (null unless it failed).
 */
export interface AppJobRunRank {
  rank: number;
  node_uuid: string;
  node_name: string;
  gpu_indexes: number[];
  state: string;
  exit_code: number | null;
  failure: AppJobRunFailure | null;
  /** What the rank's result file reported; null when it wrote none that was taken, and in a listing. */
  result: AppJobResult | null;
  /** The rank's latest progress; null while its job wrote none. */
  progress_detail: AppJobProgress | null;
}

/**
 * A run's (a rank's) latest progress as its job wrote it: step, total and
 * eta_seconds null when it did not say; message the job's text (empty strings
 * when none); metrics its latest values; updated_at when the server took it.
 */
export interface AppJobProgress {
  step: number | null;
  total: number | null;
  eta_seconds: number | null;
  message: AppText;
  metrics: AppJobResultMetric[];
  updated_at: string;
}

/** A model a run's model parameter named: the parameter, the model's ID and its name when the run was created. */
export interface AppJobRunModel {
  param: string;
  id: number;
  name: string;
}

/** The verdict of a run's result, and of each of its checks (the check statuses). */
export type AppJobVerdict = "pass" | "warn" | "fail" | string;

/** The one figure a result leads with: its label in both languages, its value and unit. */
export interface AppJobResultHeadline {
  label: AppText;
  value: number;
  unit: string;
}

/** One measurement of a check. */
export interface AppJobResultMetric {
  name: string;
  value: number;
  unit: string;
}

/** What a check is about: a node, a card (gpu_index is its host device index) or a link. */
export interface AppJobResultEntity {
  kind: "node" | "gpu" | "link" | string;
  gpu_index: number | null;
}

/**
 * One check of a result: what it looked at, its status (pass, warn, fail,
 * skip, na) and the app's code with its values ("" and {} when none), what it
 * measured and its title (empty strings when none).
 */
export interface AppJobResultCheck {
  id: string;
  status: string;
  entity: AppJobResultEntity | null;
  code: string;
  params: Record<string, string>;
  metrics: AppJobResultMetric[];
  title: AppText;
}

/**
 * A result file as the platform took it. consistent says the verdict agrees
 * with the exit code (the run's success or failure follows the exit code
 * either way). A run on one node carries its file; a run over several nodes
 * the worst verdict of its ranks with rank 0's headline, and its checks are
 * [] (each rank's are under ranks[].result). In a listing checks is [] and
 * ranks[].result null: only one run carries the checks.
 */
export interface AppJobResult {
  verdict: AppJobVerdict;
  consistent: boolean;
  headline: AppJobResultHeadline | null;
  checks: AppJobResultCheck[];
}

/** Who started a run. */
export interface AppJobRunUser {
  id: number;
  username: string;
}

/** The states of a run; succeeded, failed and canceled are final. */
export type AppJobRunState = "waiting" | "pending" | "pulling" | "running" | "canceling" | "succeeded" | "failed" | "canceled";

/** One run of a job against an instance. */
export interface AppJobRun {
  id: string;
  instance_id: string;
  app: string;
  job: string;
  state: AppJobRunState | string;
  /** null until the job exited. */
  exit_code: number | null;
  /** null unless the run failed. */
  failure: AppJobRunFailure | null;
  /** The image pull's progress, 0..1, while pulling. */
  progress: number;
  node_uuid: string;
  node_name: string;
  gpu_count: number;
  gpu_indexes: number[];
  /** The values it was given, defaults included. */
  params: Record<string, string>;
  image: string;
  content_digest: string;
  /** What the server allows now. */
  cancelable: boolean;
  deletable: boolean;
  created_at: string;
  /** null until its container was first seen running. */
  started_at: string | null;
  /** null until it ended. */
  finished_at: string | null;
  updated_at: string;
  /** In rank order; a single-node run has one, rank 0, which is the run itself. */
  ranks: AppJobRunRank[];
  /** The console page that shows this run (the job's result_page with the run ID), "" when the job names none. */
  result_url: string;
  /** The run group it belongs to; "" when none. */
  group: string;
  /** How it was started: the management API (console) or its instance's app (app). */
  created_via: "console" | "app";
  /** The account it was started for; null when none is known (an app that forwarded no user). */
  created_by: AppJobRunUser | null;
  /** What the job reported; null when no rank wrote a result file that was taken. */
  result: AppJobResult | null;
  /** The ranks whose result file the platform did not take (APP_JOB_RESULT_INVALID: rank, reason, path). */
  result_warnings: AppJobRunFailure[];
  /** When a waiting run began to wait (its creation); null unless it waits. */
  waiting_since: string | null;
  /** When a run created with a wait gives up waiting; null for one created without. */
  wait_deadline: string | null;
  /**
   * Why a waiting run cannot claim its cards now (APP_JOB_CARD_BUSY with node,
   * gpu_index, reason - queued: an earlier waiting run wants it; APP_JOB_CARDS_SHORT
   * with node, want, idle); null when its turn comes with the next pass, and for
   * a run that does not wait. The server knows no position in the queue.
   */
  wait_reason: AppJobRunFailure | null;
  /** Rank 0's latest progress (each rank's under ranks[]); null while its job wrote none. */
  progress_detail: AppJobProgress | null;
  /** The time between SIGTERM and SIGKILL when the run is canceled. */
  cancel_grace_seconds: number;
  /** The models its model parameters named ([] for none). */
  models: AppJobRunModel[];
}

/**
 * A run group of an instance: how many runs it has, how many have not ended
 * (active) and how many are in each state (only states with runs).
 */
export interface AppJobRunGroup {
  group: string;
  instance_id: string;
  total: number;
  active: number;
  counts: Record<string, number>;
  first_created_at: string;
  last_created_at: string;
  /** null while no run of the group has ended. */
  last_finished_at: string | null;
  /** The worst result verdict of the group's ended runs; "" while none reported a result. */
  verdict: AppJobVerdict | "";
  /** How many ended runs reported each verdict ({} for none). */
  verdicts: Record<string, number>;
  /** Changes whenever the summary does. */
  marker: string;
}

/** A group cancel's outcome: the runs it asked to end, by ID ([] when every run had ended), and the group after. */
export interface AppJobRunGroupCancel {
  canceled: string[];
  group: AppJobRunGroup;
}

/**
 * The filter of the cluster-wide list of runs: app, instance, job and state
 * take values that are sent comma-separated; node (a node UUID) and group (one
 * run group name) take one. An unknown value is refused (LIST_FILTER_INVALID).
 */
export interface AppJobRunFilter {
  app?: string[];
  instance?: string[];
  job?: string[];
  state?: string[];
  node?: string;
  group?: string;
  limit?: number;
  /** The `next` of the previous page. */
  cursor?: string;
}

/** A page of runs, newest first; next is "" on the last page. */
export interface AppJobRunPage {
  items: AppJobRun[];
  next: string;
}

/**
 * AppJobParamProblems is a refused run whose parameters have problems (422
 * APP_JOB_PARAMS_INVALID): problems lists each, its params.param naming the
 * parameter it belongs to.
 */
export class AppJobParamProblems extends Error {
  readonly problems: AppProblem[];
  readonly error: APIError;
  constructor(error: APIError, problems: AppProblem[]) {
    super(error.message);
    this.name = "AppJobParamProblems";
    this.error = error;
    this.problems = problems;
  }
}

const instancePath = (id: string, rest = "") => `/api/v1/app-instances/${encodeURIComponent(id)}${rest}`;
const runPath = (id: string, rest = "") => `/api/v1/app-job-runs/${encodeURIComponent(id)}${rest}`;
const groupPath = (id: string, group: string, rest = "") => instancePath(id, `/job-run-groups/${encodeURIComponent(group)}${rest}`);

async function createJobRun(instanceID: string, body: AppJobRunCreateRequest): Promise<AppJobRun> {
  const path = instancePath(instanceID, "/job-runs");
  const res = await fetch(path, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    // The problems ride beside the product error; read them before the error consumes the body.
    let problems: AppProblem[] = [];
    try {
      const payload = (await res.clone().json()) as { problems?: AppProblem[] };
      if (Array.isArray(payload.problems)) problems = payload.problems;
    } catch {
      // Not JSON: the error below says what the answer was.
    }
    const error = await localizedResponseError(res, `${path}: ${res.status}`);
    if (error instanceof APIError && problems.length > 0) throw new AppJobParamProblems(error, problems);
    throw error;
  }
  return res.json() as Promise<AppJobRun>;
}

/** The page size the console asks for. */
export const JOB_RUN_PAGE = 20;

const LIST_FIELDS = ["app", "instance", "job", "state"] as const;
const SINGLE_FIELDS = ["node", "group"] as const;

/** The query of the cluster-wide list for filter: set fields only, lists comma-separated. */
export function runFilterQuery(filter: AppJobRunFilter): string {
  const query = new URLSearchParams();
  for (const field of LIST_FIELDS) {
    const values = (filter[field] ?? []).filter((value) => value !== "");
    if (values.length > 0) query.set(field, values.join(","));
  }
  for (const field of SINGLE_FIELDS) {
    const value = filter[field];
    if (value) query.set(field, value);
  }
  if (filter.limit !== undefined) query.set("limit", String(filter.limit));
  if (filter.cursor) query.set("cursor", filter.cursor);
  return query.toString();
}

export const appJobsApi = {
  /**
   * The run form's dictionary; models are the models chosen for the job's model
   * parameters (param -> model ID), so each node says whether it can read them.
   */
  options: (instanceID: string, job: string, models: Record<string, number> = {}) => {
    const query = new URLSearchParams({ job });
    const chosen = Object.entries(models).filter(([, id]) => id > 0).map(([param, id]) => `${param}:${id}`);
    if (chosen.length > 0) query.set("model", chosen.join(","));
    return getJSON<AppJobOptions>(`${instancePath(instanceID, "/job-options")}?${query}`);
  },
  createRun: createJobRun,
  /**
   * An instance's runs newest first; before is the last run of the previous
   * page, group one run group only, state these states only.
   */
  runs: (instanceID: string, opts: { limit?: number; before?: string; group?: string; state?: string[] } = {}) => {
    const query = new URLSearchParams({ limit: String(opts.limit ?? JOB_RUN_PAGE) });
    if (opts.before) query.set("before", opts.before);
    if (opts.group) query.set("group", opts.group);
    if (opts.state && opts.state.length > 0) query.set("state", opts.state.join(","));
    return getJSON<CursorPage<AppJobRun>>(`${instancePath(instanceID, "/job-runs")}?${query}`);
  },
  /** The summary of one run group of an instance (404 APP_JOB_GROUP_NOT_FOUND when it has no run). */
  group: (instanceID: string, group: string) => getJSON<AppJobRunGroup>(groupPath(instanceID, group)),
  /** Cancels every run of the group that has not ended, in one transaction. */
  cancelGroup: (instanceID: string, group: string) => sendJSON<AppJobRunGroupCancel>("POST", groupPath(instanceID, group, "/cancel")),
  /** The runs of every instance, newest first, as the filter selects. */
  list: (filter: AppJobRunFilter = {}) => {
    const query = runFilterQuery(filter);
    return getJSON<AppJobRunPage>(`/api/v1/app-job-runs${query ? `?${query}` : ""}`);
  },
  run: (id: string) => getJSON<AppJobRun>(runPath(id)),
  cancel: (id: string) => sendJSON<AppJobRun>("POST", runPath(id, "/cancel")),
  remove: (id: string) => sendJSON<void>("DELETE", runPath(id)),
  /**
   * The SSE route of the run's container logs: the last lines, then what
   * follows. rank picks a rank of a run over several nodes (the server
   * reads rank 0 when none is given).
   */
  logsPath: (id: string, rank?: number) => runPath(id, rank === undefined ? "/logs" : `/logs?rank=${rank}`),
};
