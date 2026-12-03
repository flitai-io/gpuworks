// Apps fixtures shaped like the server's wire DTOs (internal/server/api/dto/apps.go),
// with every field the server always sends.
import type { AppCatalogEntry, AppInstanceDetail, AppJob, AppPlacement, AppProblem } from "../../src/appsApi.ts";
import type { AppJobOptions, AppJobResult, AppJobRun, AppJobRunGroup } from "../../src/appJobsApi.ts";

export function job(overrides: Partial<AppJob> = {}): AppJob {
  return {
    name: "burn",
    title: { en: "Burn the GPUs", zh: "GPU 压力测试" },
    description: { en: "Runs every card at full load.", zh: "让每张卡满载。" },
    gpus: 1,
    gpu_vendors: [],
    gpu_min_memory_gib: 0,
    privileged: false,
    cancel_grace_seconds: 30,
    rdma: false,
    gateway: false,
    calls: false,
    platform: [],
    params: [
      { name: "SECONDS", type: "int", default: "60", required: false, title: { en: "Duration", zh: "时长" }, description: { en: "How long to burn.", zh: "持续多久。" }, min: 1, max: 3600, options: [] },
      { name: "MODE", type: "enum", default: null, required: true, title: { en: "Mode", zh: "模式" }, description: { en: "", zh: "" }, min: null, max: null, options: ["fp32", "tensor"] },
    ],
    ...overrides,
  };
}

export function catalogEntry(overrides: Partial<AppCatalogEntry> = {}): AppCatalogEntry {
  return {
    name: "evalscope",
    title: { en: "EvalScope", zh: "EvalScope 评测" },
    description: { en: "Evaluate deployed models.", zh: "评测已部署的模型。" },
    source: "imported",
    resident: true,
    entry_mode: "port",
    gateway: true,
    sandbox: "",
    data: { prefer: "shared", allow_local: false },
    views: [],
    jobs: [],
    instances: 0,
    removable: true,
    created_at: "2026-11-30T08:00:00Z",
    updated_at: "2026-11-30T08:00:00Z",
    ...overrides,
  };
}

export function instance(overrides: Partial<AppInstanceDetail> = {}): AppInstanceDetail {
  return {
    id: "inst-1",
    name: "evalscope",
    app: "evalscope",
    title: { en: "EvalScope", zh: "EvalScope 评测" },
    node_uuid: "node-1",
    node_name: "gpu-a",
    storage_id: 3,
    storage_name: "shared-nfs",
    storage_type: "nfs",
    desired: "running",
    state: "running",
    code: "",
    message: "",
    step: "",
    probe: null,
    progress: 0,
    generation: 1,
    entry_mode: "port",
    entry_path: "",
    entry_port: 28801,
    web_port: 28200,
    gateway_port: 28201,
    sandbox: { available: false, reason: "", containers: 0, memory_bytes: 0 },
    actions: ["open", "stop", "restart", "delete"],
    created_at: "2026-11-30T09:00:00Z",
    updated_at: "2026-11-30T09:00:00Z",
    access: { gateway_url: "http://127.0.0.1:28201/v1", gateway_key_masked: "gw-****abcd" },
    data_dirs: [],
    ...overrides,
  };
}

export function problem(overrides: Partial<AppProblem> = {}): AppProblem {
  return {
    path: "x-gpuworks.schema",
    line: 3,
    column: 11,
    code: "APP_SCHEMA_UNSUPPORTED",
    params: { schema: "9", want: "1" },
    message: "schema \"9\" is not supported (this version reads 1)",
    ...overrides,
  };
}

export const list = <T,>(items: T[]) => ({ items, total: items.length });

/** The run form's options for job(): the instance's node with three idle cards, another that cannot take the run. */
export function jobOptions(overrides: Partial<AppJobOptions> = {}): AppJobOptions {
  // The server derives the card rule from the job's minimum.
  const gpus = (overrides.job ?? job()).gpus;
  return {
    job: job(),
    gpus_min: gpus,
    gpus_optional: gpus === 0,
    gpus_default: gpus === 0 ? "none" : "all_idle",
    nodes_min: 1,
    nodes_max: 1,
    network_groups: [],
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "", cards: [
        { index: 0, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" },
        { index: 1, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" },
        { index: 3, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" },
      ], multi_node_reason: "", network_groups: [], missing_models: [], wait_eligible: true },
      { node_uuid: "node-2", node_name: "gpu-b", eligible: false, reason: "agent", cards: [], multi_node_reason: "", network_groups: [], missing_models: [], wait_eligible: false },
    ],
    model_params: [],
    wait: { max_timeout_seconds: 86400, default_timeout_seconds: 3600, max_per_instance: 32, max_platform: 1000, waiting_instance: 0, waiting_platform: 0, full: [] },
    cancel_grace_seconds: 30,
    ...overrides,
  };
}

/** A run as the server sends it, by default one that succeeded. */
export function jobRun(overrides: Partial<AppJobRun> = {}): AppJobRun {
  const run: Omit<AppJobRun, "ranks"> & { ranks?: AppJobRun["ranks"] } = {
    id: "jobrun-000000000001",
    instance_id: "inst-1",
    app: "evalscope",
    job: "burn",
    state: "succeeded",
    result_url: "",
    exit_code: 0,
    failure: null,
    progress: 0,
    node_uuid: "node-1",
    node_name: "gpu-a",
    gpu_count: 1,
    gpu_indexes: [0],
    params: { MODE: "fp32", SECONDS: "60" },
    image: "gpuworks/app-acceptance:0.2.0",
    content_digest: "0123456789abcdef0123456789abcdef",
    cancelable: false,
    deletable: true,
    created_at: "2026-11-30T10:00:00Z",
    started_at: "2026-11-30T10:00:05Z",
    finished_at: "2026-11-30T10:01:05Z",
    updated_at: "2026-11-30T10:01:05Z",
    group: "",
    created_via: "console",
    created_by: null,
    result: null,
    result_warnings: [],
    waiting_since: null,
    wait_deadline: null,
    wait_reason: null,
    progress_detail: null,
    cancel_grace_seconds: 30,
    models: [],
    ...overrides,
  };
  // A single-node run has one rank, rank 0, which is the run itself.
  return {
    ...run,
    ranks: run.ranks ?? [{ rank: 0, node_uuid: run.node_uuid, node_name: run.node_name, gpu_indexes: run.gpu_indexes,
      state: run.state, exit_code: run.exit_code, failure: run.failure, result: null, progress_detail: run.progress_detail }],
  };
}

/** A result file as the server sends it: a passing, consistent one without a headline or checks unless given. */
export function jobResult(overrides: Partial<AppJobResult> = {}): AppJobResult {
  return { verdict: "pass", consistent: true, headline: null, checks: [], ...overrides };
}

/** A run group's summary as the server sends it: three runs, one still running. */
export function jobGroup(overrides: Partial<AppJobRunGroup> = {}): AppJobRunGroup {
  return {
    group: "nightly",
    instance_id: "inst-1",
    total: 3,
    active: 1,
    counts: { running: 1, succeeded: 2 },
    first_created_at: "2026-11-30T09:00:00Z",
    last_created_at: "2026-11-30T10:00:00Z",
    last_finished_at: "2026-11-30T09:30:00Z",
    verdict: "",
    verdicts: {},
    marker: "m",
    ...overrides,
  };
}

/** A run that is still running. */
export function runningRun(overrides: Partial<AppJobRun> = {}): AppJobRun {
  return jobRun({ state: "running", exit_code: null, cancelable: true, deletable: false, finished_at: null, ...overrides });
}

/** The create dialog's dictionary: a shared storage that can hold the data, a disabled one, and two nodes. */
export function placement(overrides: Partial<AppPlacement> = {}): AppPlacement {
  return {
    storages: [
      { id: 3, name: "shared-nfs", type: "nfs", default: true, eligible: true, reason: "" },
      { id: 4, name: "scratch", type: "local", default: false, eligible: false, reason: "disabled" },
    ],
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "" },
      { node_uuid: "node-2", node_name: "gpu-b", eligible: false, reason: "offline" },
    ],
    ...overrides,
  };
}
