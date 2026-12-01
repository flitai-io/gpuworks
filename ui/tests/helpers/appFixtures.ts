// Apps fixtures shaped like the server's wire DTOs (internal/server/api/dto/apps.go),
// with every field the server always sends.
import type { AppCatalogEntry, AppInstanceDetail, AppJob, AppProblem } from "../../src/appsApi.ts";

export function job(overrides: Partial<AppJob> = {}): AppJob {
  return {
    name: "burn",
    title: { en: "Burn the GPUs", zh: "GPU 压力测试" },
    description: { en: "Runs every card at full load.", zh: "让每张卡满载。" },
    gpus: 1,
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
    trusted: false,
    resident: true,
    entry_mode: "port",
    gateway: true,
    sandbox: "",
    data: { prefer: "shared", allow_local: false },
    views: [],
    jobs: [],
    instances: 0,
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
    progress: 0,
    generation: 1,
    entry_mode: "port",
    entry_path: "",
    entry_port: 28801,
    web_port: 28200,
    gateway_port: 28201,
    sandbox: { available: false, reason: "", containers: 0, memory_bytes: 0 },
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
