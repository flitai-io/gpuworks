// Client for an app's job runs (docs/how-to/run-apps.md, docs/reference/api.md
// "Job runs"): the options the run form is built from, starting a run against
// an instance, an instance's runs, one run, cancelling and deleting it, and
// its container's logs. Every route is for administrators. The wire types
// mirror the server's DTOs (internal/server/api/dto/app_jobs.go).
import { APIError } from "./apiError";
import { getJSON, localizedResponseError, sendJSON, type CursorPage } from "./api";
import type { AppJob, AppProblem, AppText } from "./appsApi";

/**
 * One card of a node the options list: its device index, model and memory.
 * reason, when the server sends one, says why the job cannot use it (vendor:
 * the job does not run on its vendor; memory: it has too little memory);
 * busy, when the server sends it, says another run holds it. The server
 * decides which cards a run may be given; the form only shows its answer.
 */
export interface AppJobCard {
  index: number;
  name: string;
  memory_bytes: number;
  busy?: boolean;
  reason?: "vendor" | "memory" | string;
}

/**
 * One node a run could use. eligible says it may start there now; reason
 * says why not (offline, agent, storage, local, cards, vendor, memory).
 */
export interface AppJobNodeOption {
  node_uuid: string;
  node_name: string;
  eligible: boolean;
  reason: string;
  /** Its idle cards, the ones a run may be given. */
  cards: AppJobCard[];
  /**
   * For a job that spans nodes: why the node cannot be a rank of a run over
   * several nodes (agent, vendor); "" when it can.
   */
  multi_node_reason: string;
  /** The keys of the network groups it is in (AppJobOptions.network_groups). */
  network_groups: string[];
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
  /** How many nodes a run may span (1 and 1 for a single-node job). */
  nodes_min: number;
  nodes_max: number;
  /** The groups a run over several nodes takes all its nodes from ([] for a single-node job). */
  network_groups: AppJobNetworkGroup[];
  nodes: AppJobNodeOption[];
}

/**
 * Which cards of a node a run gets, by a rule the server applies when the
 * run starts: every idle card of the node, or that many idle cards.
 */
export type AppJobGPURule = { rule: "all_idle" } | { rule: "count"; count: number };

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
  /** Idle cards of that node (at least the job's gpus; [] for a CPU-only job), or a rule instead (gpus). */
  gpu_indexes?: number[];
  gpus?: AppJobGPURule;
  /**
   * A run over several nodes instead of node_uuid and the cards (then "" and
   * []): rank i (0 the master) on ranks[i]; every rank as many cards as
   * rank 0.
   */
  ranks?: AppJobRankPlacement[];
  /** Names the runs that belong together (a comparison across nodes); optional. */
  group?: string;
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

/** One check of a result: what it looked at (a card), its status and code, the values it measured. */
export interface AppJobResultCheck {
  id: string;
  status: string;
  entity: { kind: string; gpu_index: number } | null;
  code: string;
  params: Record<string, string> | null;
  metrics: AppJobResultMetric[];
  title: AppText;
}

/**
 * What a run reports when its job reports one. A list row carries only the
 * verdict and the headline; one run also its checks.
 */
export interface AppJobResult {
  verdict: AppJobVerdict;
  headline: AppJobResultHeadline | null;
  checks?: AppJobResultCheck[];
}

/** Who started a run. */
export interface AppJobRunUser {
  id: number;
  username: string;
}

/** The states of a run; succeeded, failed and canceled are final. */
export type AppJobRunState = "pending" | "pulling" | "running" | "canceling" | "succeeded" | "failed" | "canceled";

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
  /** What the run belongs to (a comparison across nodes); "" when none. Absent on an older server. */
  group?: string;
  /** How it was started (console, api, ...); absent on an older server. */
  created_via?: string;
  /** Who started it; null when unknown, absent on an older server. */
  created_by?: AppJobRunUser | null;
  /** What the job reported; null until it did or when it reports none, absent on an older server. */
  result?: AppJobResult | null;
}

/**
 * The filter of the cluster-wide list of runs: each field takes values that
 * are sent comma-separated. An unknown value is refused (LIST_FILTER_INVALID).
 */
export interface AppJobRunFilter {
  app?: string[];
  instance?: string[];
  job?: string[];
  state?: string[];
  node?: string[];
  group?: string[];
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

const FILTER_FIELDS = ["app", "instance", "job", "state", "node", "group"] as const;

/** The query of the cluster-wide list for filter: set fields only, values comma-separated. */
export function runFilterQuery(filter: AppJobRunFilter): string {
  const query = new URLSearchParams();
  for (const field of FILTER_FIELDS) {
    const values = (filter[field] ?? []).filter((value) => value !== "");
    if (values.length > 0) query.set(field, values.join(","));
  }
  if (filter.limit !== undefined) query.set("limit", String(filter.limit));
  if (filter.cursor) query.set("cursor", filter.cursor);
  return query.toString();
}

export const appJobsApi = {
  options: (instanceID: string, job: string) =>
    getJSON<AppJobOptions>(`${instancePath(instanceID, "/job-options")}?${new URLSearchParams({ job })}`),
  createRun: createJobRun,
  /** An instance's runs newest first; before is the last run of the previous page. */
  runs: (instanceID: string, opts: { limit?: number; before?: string } = {}) => {
    const query = new URLSearchParams({ limit: String(opts.limit ?? JOB_RUN_PAGE) });
    if (opts.before) query.set("before", opts.before);
    return getJSON<CursorPage<AppJobRun>>(`${instancePath(instanceID, "/job-runs")}?${query}`);
  },
  /**
   * The runs of every instance, newest first, as the filter selects. An older
   * server has no such route and answers 404: the caller falls back to runs.
   */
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
