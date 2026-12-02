// Client for the apps management endpoints (docs/how-to/run-apps.md,
// docs/reference/api.md "Apps"): the apps installed on the server
// (/api/v1/app-catalog) and the instances created from them
// (/api/v1/app-instances). Every route is for administrators. The wire types
// mirror the server's DTOs (internal/server/api/dto/apps.go).
import { APIError } from "./apiError";
import { getJSON, localizedResponseError, sendJSON, type List } from "./api";

/** An app's string in both console languages; the console picks by its own. */
export interface AppText {
  en: string;
  zh: string;
}

/** How an app's web interface is reached: below the console's origin, on an entry port of its own, or not at all. */
export type AppEntryMode = "path" | "port" | "none";

/** Where an app keeps its data; null on an app that keeps none. */
export interface AppCatalogData {
  prefer: "shared" | "local" | string;
  /** A local storage may hold it; the instance is then bound to that node. */
  allow_local: boolean;
}

/** One web interface of an app; the first of the list is the default. */
export interface AppWebView {
  key: string;
  /** An absolute path below the app's entry, e.g. /studio/. */
  path: string;
  label: AppText;
}

/** One parameter of a job, the form a run is started with. */
export interface AppJobParam {
  name: string;
  type: "string" | "int" | "number" | "bool" | "enum" | string;
  default: string | null;
  required: boolean;
  title: AppText;
  description: AppText;
  min: number | null;
  max: number | null;
  options: string[];
}

/** One run-to-completion service of an app (a job). */
export interface AppJob {
  name: string;
  title: AppText;
  description: AppText;
  /** Cards a run holds; 0 for a CPU-only job. */
  gpus: number;
  params: AppJobParam[];
}

/** One installed app. */
export interface AppCatalogEntry {
  name: string;
  title: AppText;
  description: AppText;
  source: "builtin" | "imported" | string;
  trusted: boolean;
  /** It has a resident service, so instances can be created from it. */
  resident: boolean;
  entry_mode: AppEntryMode | string;
  gateway: boolean;
  /** The sandbox runtime its resident service needs ("docker"); "" when none. */
  sandbox: string;
  data: AppCatalogData | null;
  views: AppWebView[];
  jobs: AppJob[];
  /** How many instances it has. */
  instances: number;
  /**
   * Whether the app can be deleted at all (false for a built-in app the
   * server ships); the console offers no delete when the server says false.
   */
  removable: boolean;
  created_at: string;
  updated_at: string;
}

/** One problem of an app file: where it is, its stable code and parameters, and the English text. */
export interface AppProblem {
  /** Where in the file (services.web.environment.FOO); "" for the file as a whole. */
  path: string;
  /** 0 when unknown. */
  line: number;
  column: number;
  code: string;
  params: Record<string, string> | null;
  message: string;
}

export interface AppImportRequest {
  /** The compose file's text. */
  compose: string;
  /** Serve the app's pages under the console's own origin. */
  trusted: boolean;
}

export interface AppImportResult {
  app: AppCatalogEntry;
  /** false when an app of the same name was replaced. */
  created: boolean;
  /** Instances that get a new container from the new content. */
  recreated: number;
  /** Those instances by name, with the ports the import gave each (web_port, endpoint_port). */
  recreated_instances: AppImportInstance[];
  /** What the import did, by code, when that is not plain (APP_IMPORT_UNCHANGED); null otherwise. */
  notice: { code: string; params: Record<string, string>; message: string } | null;
  /** For an unchanged file: the instances a restart would recreate, so a rebuilt image under the same tag runs. */
  restart_instances: AppImportInstance[];
}

/** An instance an import recreated, and the ports of its node it was given. */
export interface AppImportInstance {
  id: string;
  name: string;
  assigned: ("web_port" | "endpoint_port" | string)[];
}

/** The code sandbox endpoint of an instance, as its node reported it. */
export interface AppSandbox {
  available: boolean;
  reason: string;
  containers: number;
  memory_bytes: number;
}

/**
 * The states an instance can be in; pending means its node has not reported
 * this generation yet, jobs_only that its app has only jobs (no container).
 */
export type AppState = "pending" | "node_offline" | "pulling" | "starting" | "running" | "stopped" | "failed" | "removing" | "jobs_only";

/** What a starting instance is doing, as its node reports it. */
export type AppStep = "creating_container" | "awaiting_health";

/**
 * An instance's health probe: what it asks (path at the root of port, "" path:
 * a connection to the port) and what it last saw (an HTTP status, or the class
 * of the connection error), with the server's hint of what that means.
 */
export interface AppProbe {
  port: number;
  path: string;
  status: number;
  error: "" | "connection_refused" | "connection_reset" | "timeout" | "other" | string;
  hint: "" | "identity" | "base_path" | "listen" | "slow" | string;
}

/** What an administrator may do with an instance now, as the server computes it. */
export type AppInstanceAction = "open" | "start" | "stop" | "restart" | "delete" | "run_jobs";

/** One app instance as the list shows it. */
export interface AppInstance {
  id: string;
  /** The instance's name (slug), unique among instances. */
  name: string;
  app: string;
  title: AppText;
  node_uuid: string;
  node_name: string;
  storage_id: number;
  storage_name: string;
  storage_type: string;
  desired: "running" | "stopped" | string;
  state: AppState | string;
  /** A failure's stable code (APP_IMAGE_PULL_FAILED, ...); "" when none. */
  code: string;
  message: string;
  /** What a starting instance is doing (creating_container, awaiting_health); "" otherwise. */
  step: AppStep | string;
  /** The health probe while the node waits for it and after APP_UNHEALTHY; null otherwise. */
  probe: AppProbe | null;
  /** The image pull's progress, 0..1, while pulling. */
  progress: number;
  generation: number;
  entry_mode: AppEntryMode | string;
  /** The path below the console's origin the app is served at (/app/<name>/) in entry mode path; "" otherwise. */
  entry_path: string;
  /** The entry port in entry mode port; 0 while none is assigned. */
  entry_port: number;
  web_port: number;
  gateway_port: number;
  sandbox: AppSandbox;
  /** The actions the server allows now; the console offers these and no others. */
  actions: (AppInstanceAction | string)[];
  created_at: string;
  updated_at: string;
}

/** How the app reaches deployed models: the gateway address inside its container and its key, masked. */
export interface AppAccess {
  gateway_url: string;
  gateway_key_masked: string;
}

/** One storage directory bound into the instance's container. */
export interface AppDataDir {
  /** Relative to the storage root. */
  path: string;
  /** The path inside the container. */
  mount: string;
  read_only: boolean;
  label: AppText | null;
}

/** One instance with its access to deployed models and its data directories. */
export interface AppInstanceDetail extends AppInstance {
  access: AppAccess | null;
  data_dirs: AppDataDir[];
}

export interface AppInstanceCreateRequest {
  app: string;
  /** "" for the server to choose: the app's name, then <app>-2, -3... */
  name: string;
  /** "" for the server to choose a node. */
  node_uuid: string;
  /** Required for an app that keeps data, 0 for one that keeps none. */
  storage_id: number;
}

/** A storage the create dialog offers: whether it can hold the app's data, and why not (disabled, local). */
export interface AppPlacementStorage {
  id: number;
  name: string;
  type: string;
  default: boolean;
  eligible: boolean;
  reason: string;
}

/** A node the create dialog offers: whether it can take the instance, and why not (offline, agent, storage). */
export interface AppPlacementNode {
  node_uuid: string;
  node_name: string;
  eligible: boolean;
  reason: string;
}

/** Where an instance of an app can go, by the rules its creation applies. */
export interface AppPlacement {
  storages: AppPlacementStorage[];
  nodes: AppPlacementNode[];
}

/** A single-use ticket into an instance's entry port. */
export interface AppTicket {
  url: string;
  entry_port: number;
}

/**
 * AppFileProblems is a refused import: the file has problems (422
 * APP_FILE_INVALID) and nothing was installed. message is the localized
 * summary; problems lists each one.
 */
export class AppFileProblems extends Error {
  readonly problems: AppProblem[];
  readonly error: APIError;
  constructor(error: APIError, problems: AppProblem[]) {
    super(error.message);
    this.name = "AppFileProblems";
    this.error = error;
    this.problems = problems;
  }
}

const instancePath = (id: string, rest = "") => `/api/v1/app-instances/${encodeURIComponent(id)}${rest}`;

async function importApp(body: AppImportRequest): Promise<AppImportResult> {
  const path = "/api/v1/app-catalog";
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
    if (error instanceof APIError && problems.length > 0) throw new AppFileProblems(error, problems);
    throw error;
  }
  return res.json() as Promise<AppImportResult>;
}

export const appsApi = {
  catalog: () => getJSON<List<AppCatalogEntry>>("/api/v1/app-catalog"),
  importApp,
  deleteApp: (name: string) => sendJSON<void>("DELETE", `/api/v1/app-catalog/${encodeURIComponent(name)}`),
  /** Where an instance of app can go; the nodes are weighed with storage storageID (0: none chosen). */
  placement: (name: string, storageID = 0) => {
    const query = storageID ? `?${new URLSearchParams({ storage_id: String(storageID) })}` : "";
    return getJSON<AppPlacement>(`/api/v1/app-catalog/${encodeURIComponent(name)}/placement${query}`);
  },
  instances: () => getJSON<List<AppInstance>>("/api/v1/app-instances"),
  instance: (id: string) => getJSON<AppInstanceDetail>(instancePath(id)),
  createInstance: (body: AppInstanceCreateRequest) => sendJSON<AppInstance>("POST", "/api/v1/app-instances", body),
  start: (id: string) => sendJSON<void>("POST", instancePath(id, "/start")),
  stop: (id: string) => sendJSON<void>("POST", instancePath(id, "/stop")),
  restart: (id: string) => sendJSON<void>("POST", instancePath(id, "/restart")),
  deleteInstance: (id: string) => sendJSON<void>("DELETE", instancePath(id)),
  revealKey: (id: string) => sendJSON<{ key: string }>("POST", instancePath(id, "/gateway-key/reveal")),
  resetKey: (id: string) => sendJSON<void>("POST", instancePath(id, "/gateway-key/reset")),
  /** A one-time ticket into the instance's entry port (entry mode port only). */
  ticket: (id: string) => sendJSON<AppTicket>("POST", instancePath(id, "/ticket")),
  /** The SSE route of the instance's container logs: the last lines, then what follows. */
  logsPath: (id: string) => instancePath(id, "/logs"),
};
