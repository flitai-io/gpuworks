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
  /** The vendors the job runs on; [] for any. */
  gpu_vendors: string[];
  /** The least memory in GiB each card needs; 0 for no minimum. */
  gpu_min_memory_gib: number;
  /** Its containers run privileged. */
  privileged: boolean;
  params: AppJobParam[];
  /** The time between SIGTERM and SIGKILL when a run is canceled (the job's, else the default). */
  cancel_grace_seconds: number;
  /** Its containers get the node's RDMA devices. */
  rdma: boolean;
  /** What its runs reach through their node endpoint: the inference gateway, other apps' APIs, these platform APIs. */
  gateway: boolean;
  calls: boolean;
  platform: string[];
}

/** One HTTP API the app offers other apps through the platform. */
export interface AppAPI {
  name: string;
  path: string;
  methods: string[];
  title: AppText;
  description: AppText;
}

/** One page of the app's web interface that opens with parameters. */
export interface AppPage {
  key: string;
  path: string;
  title: AppText;
  description: AppText;
  params: AppJobParam[];
}

/**
 * One permission of an app, as the server derives it from the app file:
 * whether it is a risky one an administrator grants on purpose, and whether
 * it is granted now. The names: risky console_origin, gateway, calls,
 * sandbox, platform.jobs, privileged; informational data, gpus, multi_node,
 * host_network, api, pages.
 */
export interface AppCapability {
  name: string;
  risky: boolean;
  granted: boolean;
}

/** One installed app. */
export interface AppCatalogEntry {
  name: string;
  title: AppText;
  description: AppText;
  source: "builtin" | "imported" | string;
  /** It has a resident service, so instances can be created from it. */
  resident: boolean;
  entry_mode: AppEntryMode | string;
  gateway: boolean;
  /** The sandbox runtime its resident service needs ("docker"); "" when none. */
  sandbox: string;
  data: AppCatalogData | null;
  views: AppWebView[];
  jobs: AppJob[];
  /** HTTP APIs it offers other apps; [] or absent when none. */
  apis?: AppAPI[];
  /** Pages of its web interface that open with parameters; [] or absent when none. */
  pages?: AppPage[];
  /** It calls other apps. */
  calls?: boolean;
  /** Its permissions; absent from a server that does not derive them, and then none is shown. */
  capabilities?: AppCapability[];
  /** The storage paths an administrator lets its workspaces mount; [] or absent when none. */
  storage_mounts?: AppStorageMountGrant[];
  /** The server lets an administrator change which risky permissions it holds (an imported app with one); absent is false. */
  grants_editable?: boolean;
  /** The server lets an administrator change the storage paths its workspaces may mount, built in or imported; absent is false. */
  storage_mounts_editable?: boolean;
  /** The address of its icon; absent when it has none and the console draws a letter. */
  icon?: string;
  /** How many instances it has. */
  instances: number;
  /**
   * Whether the app can be deleted at all; the console offers no delete
   * when the server says false.
   */
  removable: boolean;
  /** Its current version ("" when its file names none); absent from an older server. */
  version?: string;
  /** Where that version came from: builtin, index or import, and the repository of an index version. */
  origin?: string;
  repository?: string;
  /** How many versions it keeps, the current one among them. */
  versions_kept?: number;
  /** The newest installable version above it its repositories offer; null when none. */
  update_available?: AppUpdate | null;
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

/**
 * A storage path an app's workspaces may mount: a storage, a path within it
 * ("" for the whole storage) and whether the mount is read-only (ADR 0153).
 */
export interface AppStorageMountGrant {
  storage_id: number;
  path_prefix: string;
  read_only: boolean;
}

export interface AppImportRequest {
  /** The compose file's text. */
  compose: string;
  /** The risky permissions the administrator grants, by name. */
  grants: string[];
  /** Replaces the storage paths the app's workspaces may mount; absent keeps them, [] none. */
  storage_mounts?: AppStorageMountGrant[];
  /** Install a version below one whose data refuses a downgrade. */
  force?: boolean;
  /** Move this instance alone. */
  instance?: string;
}

/** A newer version a repository offers. */
export interface AppUpdate {
  version: string;
  repository: string;
}

/** What installing a file changes in the installed app's version. */
export interface AppVersionChange {
  from: string;
  to: string;
  /** upgrade, downgrade, same, or unversioned (a side names no version). */
  kind: string;
  /** The installed version's data refuses this downgrade: the install needs force. */
  refused: boolean;
}

/** One kept version of an installed app: GET /api/v1/app-catalog/{name}/versions. */
export interface AppVersionEntry {
  id: number;
  version: string;
  digest: string;
  origin: string;
  repository: string;
  installed_at: string;
  current: boolean;
  instances: number;
  kind: string;
  downgrade_refused: boolean;
}

/** A stable code with its parameters and the English fallback. */
export interface AppReason {
  code: string;
  params: Record<string, string> | null;
  message: string;
}

/** One version a repository offers. */
export interface AppAvailableVersion {
  version: string;
  requires: string;
  installable: boolean;
  reason: AppReason | null;
  capabilities: string[];
  changelog: AppText;
  released_at: string;
  images: { ref: string; digest: string; sources: string[]; size_bytes: number }[];
}

/** One app a repository offers: GET /api/v1/app-catalog/available. */
export interface AppAvailable {
  repository: string;
  name: string;
  title: AppText;
  description: AppText;
  installed: { version: string; source: string; origin: string; repository: string } | null;
  versions: AppAvailableVersion[];
  /** What the console offers, as the server decides: install, upgrade or none. */
  action: "install" | "upgrade" | "none" | string;
  /** The version that action installs; "" with none. */
  target: string;
}

export interface AppAvailableList {
  items: AppAvailable[];
  errors: (AppReason & { repository: string })[];
}

/** An app repository: GET /api/v1/app-repositories. */
export interface AppRepository {
  name: string;
  /** builtin (embedded in the server), official, or extra (added by URL). */
  kind: string;
  url: string;
  serial: number;
  refreshed_at: string | null;
  apps: number;
  cached: boolean;
  error: AppReason | null;
}

/** Installs a version a repository offers: POST /api/v1/app-catalog/install. */
export interface AppInstallRequest {
  repository: string;
  app: string;
  version: string;
  grants: string[];
  force?: boolean;
  instance?: string;
}

/** Installs a kept version again: POST /api/v1/app-catalog/{name}/rollback; grants absent keeps the app's. */
export interface AppRollbackRequest {
  id?: number;
  version?: string;
  force?: boolean;
  instance?: string;
  grants?: string[];
}

/** A preview of a file, or of a version a repository offers. */
export type AppPreviewRequest = { compose: string; instance?: string } | { repository: string; app: string; version: string; instance?: string };

/** What importing a file would do to one existing instance of the app. */
export interface AppPreviewInstance {
  id: string;
  name: string;
  /** restart: recreated from the new content; none: untouched; blocked: the import would be refused for it. */
  effect: "restart" | "none" | "blocked" | string;
  /** What a blocked instance lacks (storage). */
  lacks: string[];
}

/** What importing a file would change: POST /api/v1/app-catalog/preview. */
export interface AppPreview {
  valid: boolean;
  problems: AppProblem[];
  app: { name: string; title: AppText; description: AppText; version?: string; requires?: string; changelog?: AppText | null } | null;
  capabilities: AppCapability[];
  changes: {
    /** No app of this name is installed. */
    new: boolean;
    /** The file is the one installed. */
    unchanged: boolean;
    /** The change of the installed app's version; null for a new app. */
    version?: AppVersionChange | null;
    /** Risky permissions the file asks for that the installed app did not have. */
    capabilities_added: string[];
    instances: AppPreviewInstance[];
  };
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
  /**
   * After new storage mount grants: the app's workspaces mounting a path they
   * no longer allow (a start of each is refused); absent when there are none.
   */
  ungranted_workspaces?: AppUngrantedWorkspace[];
}

/** A workspace whose storage mount target the app's grants no longer allow, and why (the server's reason code). */
export interface AppUngrantedWorkspace {
  id: string;
  name: string;
  instance_id: string;
  instance_name: string;
  target: string;
  reason: string;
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

/**
 * AppGrantsMissing is an import refused because the file asks for risky
 * permissions the request did not grant (409 APP_GRANTS_MISSING); missing
 * names them.
 */
export class AppGrantsMissing extends Error {
  readonly missing: string[];
  readonly error: APIError;
  constructor(error: APIError, missing: string[]) {
    super(error.message);
    this.name = "AppGrantsMissing";
    this.error = error;
    this.missing = missing;
  }
}

/** One field of a storage mount grant the server refused: params.row (1-based), params.field (storage_id or path_prefix) and params.reason. */
export interface AppStorageMountProblem {
  code: string;
  params?: Record<string, unknown>;
  message: string;
}

/**
 * AppStorageMountProblems is a refusal of storage mount grants (400
 * APP_STORAGE_GRANT_INVALID): nothing was written, and problems names every
 * field at fault, by row and field.
 */
export class AppStorageMountProblems extends Error {
  readonly problems: AppStorageMountProblem[];
  readonly error: APIError;
  constructor(error: APIError, problems: AppStorageMountProblem[]) {
    super(error.message);
    this.name = "AppStorageMountProblems";
    this.error = error;
    this.problems = problems;
  }
}

const instancePath = (id: string, rest = "") => `/api/v1/app-instances/${encodeURIComponent(id)}${rest}`;

/** Sends an app file (or its grants) to path; what rides beside a refusal (problems, missing grants) becomes its own error. */
async function sendAppFile<T>(method: "POST" | "PUT", path: string, body: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    // The problems ride beside the product error; read them before the error consumes the body.
    let problems: unknown[] = [];
    let missing: string[] = [];
    try {
      const payload = (await res.clone().json()) as { problems?: unknown[]; missing?: string[] };
      if (Array.isArray(payload.problems)) problems = payload.problems;
      if (Array.isArray(payload.missing)) missing = payload.missing;
    } catch {
      // Not JSON: the error below says what the answer was.
    }
    const error = await localizedResponseError(res, `${path}: ${res.status}`);
    // The code says what the problems are: the storage mount rows, or the file's.
    if (error instanceof APIError && error.code === "APP_STORAGE_GRANT_INVALID") throw new AppStorageMountProblems(error, problems as AppStorageMountProblem[]);
    if (error instanceof APIError && problems.length > 0) throw new AppFileProblems(error, problems as AppProblem[]);
    if (error instanceof APIError && error.code === "APP_GRANTS_MISSING") throw new AppGrantsMissing(error, missing);
    throw error;
  }
  return res.json() as Promise<T>;
}

/** Whether error is the refusal of a built-in app (409 APP_BUILTIN): the server's own apps are not imported over or changed. */
export function isAppBuiltin(error: unknown): error is APIError {
  return error instanceof APIError && error.code === "APP_BUILTIN";
}

/** The base64 of a file's bytes, as a JSON byte field carries them. */
export async function blobBase64(file: Blob): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(binary);
}

const appPath = (name: string, rest = "") => `/api/v1/app-catalog/${encodeURIComponent(name)}${rest}`;

export const appsApi = {
  catalog: () => getJSON<List<AppCatalogEntry>>("/api/v1/app-catalog"),
  importApp: (body: AppImportRequest) => sendAppFile<AppImportResult>("POST", "/api/v1/app-catalog", body),
  /** What importing compose would do, changing nothing; a built-in app's file is refused (APP_BUILTIN). */
  previewApp: (compose: string) => sendAppFile<AppPreview>("POST", "/api/v1/app-catalog/preview", { compose }),
  /** What installing a file or a repository's version would do, changing nothing. */
  preview: (body: AppPreviewRequest) => sendAppFile<AppPreview>("POST", "/api/v1/app-catalog/preview", body),
  /** Installs a version a repository offers; answers like importApp. */
  install: (body: AppInstallRequest) => sendAppFile<AppImportResult>("POST", "/api/v1/app-catalog/install", body),
  /** What the repositories offer. */
  available: () => getJSON<AppAvailableList>("/api/v1/app-catalog/available"),
  /** The kept versions of an app, newest first. */
  versions: (name: string) => getJSON<List<AppVersionEntry>>(appPath(name, "/versions")),
  /** Installs a kept version again; answers like importApp. */
  rollback: (name: string, body: AppRollbackRequest) => sendAppFile<AppImportResult>("POST", appPath(name, "/rollback"), body),
  repositories: () => getJSON<List<AppRepository>>("/api/v1/app-repositories"),
  addRepository: (body: { name: string; url: string }) => sendJSON<AppRepository>("POST", "/api/v1/app-repositories", body),
  deleteRepository: (name: string) => sendJSON<void>("DELETE", `/api/v1/app-repositories/${encodeURIComponent(name)}`),
  /** "Check for updates": reads the repository's index again; nothing is installed. */
  refreshRepository: (name: string) => sendJSON<AppRepository>("POST", `/api/v1/app-repositories/${encodeURIComponent(name)}/refresh`),
  /** Takes a bundle (tar or tar.gz) as the official repository's index, for a site offline. */
  uploadBundle: async (file: Blob) => sendJSON<AppRepository>("POST", "/api/v1/app-repositories/official/upload", { bundle: await blobBase64(file) }),
  /**
   * Changes the grants of an installed imported app without a new file, and,
   * when given, replaces its storage mount grants; answers like importApp.
   */
  setGrants: (name: string, grants: string[], storageMounts?: AppStorageMountGrant[]) =>
    sendAppFile<AppImportResult>("PUT", appPath(name, "/grants"), storageMounts ? { grants, storage_mounts: storageMounts } : { grants }),
  deleteApp: (name: string) => sendJSON<void>("DELETE", appPath(name)),
  /** Where an instance of app can go; the nodes are weighed with storage storageID (0: none chosen). */
  placement: (name: string, storageID = 0) => {
    const query = storageID ? `?${new URLSearchParams({ storage_id: String(storageID) })}` : "";
    return getJSON<AppPlacement>(`${appPath(name, "/placement")}${query}`);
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
