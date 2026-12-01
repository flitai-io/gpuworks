// Client for an app's job runs (docs/how-to/run-apps.md, docs/reference/api.md
// "Job runs"): the options the run form is built from, starting a run against
// an instance, an instance's runs, one run, cancelling and deleting it, and
// its container's logs. Every route is for administrators. The wire types
// mirror the server's DTOs (internal/server/api/dto/app_jobs.go).
import { APIError } from "./apiError";
import { getJSON, localizedResponseError, sendJSON, type CursorPage } from "./api";
import type { AppJob, AppProblem } from "./appsApi";

/** One idle card of a node: its device index, model and memory. */
export interface AppJobCard {
  index: number;
  name: string;
  memory_bytes: number;
}

/**
 * One node a run could use. eligible says it may start there now; reason
 * says why not (offline, agent, storage, local, cards).
 */
export interface AppJobNodeOption {
  node_uuid: string;
  node_name: string;
  eligible: boolean;
  reason: string;
  /** Its idle cards, the ones a run may be given. */
  cards: AppJobCard[];
}

/** What the run form needs, computed by the server. */
export interface AppJobOptions {
  job: AppJob;
  nodes: AppJobNodeOption[];
}

export interface AppJobRunCreateRequest {
  job: string;
  /** By name; a parameter left out takes its default. */
  params: Record<string, string>;
  /** "" for the instance's own node. */
  node_uuid: string;
  /** Idle cards of that node, at least the job's gpus; [] for a CPU-only job. */
  gpu_indexes: number[];
}

/** How a run failed: a stable code, the values its text is built from, the English detail. */
export interface AppJobRunFailure {
  code: string;
  params: Record<string, string>;
  message: string;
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
  run: (id: string) => getJSON<AppJobRun>(runPath(id)),
  cancel: (id: string) => sendJSON<AppJobRun>("POST", runPath(id, "/cancel")),
  remove: (id: string) => sendJSON<void>("DELETE", runPath(id)),
  /** The SSE route of the run's container logs: the last lines, then what follows. */
  logsPath: (id: string) => runPath(id, "/logs"),
};
