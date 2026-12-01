// In-memory state behind the mock API. `resetDb()` restores the fixtures
// (tests call it before each case); `db.simulate` lets running tasks advance
// on every progress poll (dev mode only, tests keep it off for determinism).
import * as fx from "./fixtures";
import type {
  CustomBenchmark,
  DatasetCacheResponse,
  Endpoint,
  Extractor,
  JudgeTemplate,
  LegacyDatasetList,
  Scorer,
  StudioInfo,
  Suite,
  TaskDetail,
  Template,
} from "../api/types";

export type UploadState = {
  upload_id: string;
  files: {
    name: string;
    size_bytes: number;
    rows: number;
    format: string;
    errors: { file: string; line: number; message: string }[];
  }[];
  rows: { file: string; line: number; row: Record<string, unknown> | null; error: string | null }[];
  expires_at: string;
};

export type Db = {
  simulate: boolean;
  /** Whether the dataset hub answers: with `datasets_offline: "auto"` an unreachable hub makes uncached datasets a compile error. */
  hubReachable: boolean;
  info: StudioInfo;
  platformModels: string[];
  endpoints: Endpoint[];
  secrets: Record<string, string>;
  suites: Suite[];
  templates: Template[];
  tasks: TaskDetail[];
  benchmarks: CustomBenchmark[];
  benchmarkRows: Record<string, { file: string; line: number; row: Record<string, unknown> }[]>;
  uploads: Record<string, UploadState>;
  extractors: Extractor[];
  judges: JudgeTemplate[];
  scorers: Scorer[];
  legacy: LegacyDatasetList;
  cache: DatasetCacheResponse;
  seq: number;
};

const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

function fresh(): Db {
  return {
    simulate: false,
    hubReachable: true,
    info: clone(fx.info),
    platformModels: [...fx.platformModels],
    endpoints: clone(fx.endpoints),
    secrets: { ep_7k2m9q4x1a: "sk-test-x9Qa", "ep_9d3f0w2k5p.proxy": "http://ops:pw@proxy.corp.example:8080" },
    suites: clone(fx.suites),
    templates: clone(fx.templates),
    tasks: clone(fx.tasks),
    benchmarks: clone(fx.customBenchmarks),
    benchmarkRows: { faq: fx.faqRows.map((row, i) => ({ file: "faq.jsonl", line: i + 1, row })) },
    uploads: {},
    extractors: clone(fx.extractors),
    judges: clone(fx.judges),
    scorers: clone(fx.scorers),
    legacy: clone(fx.legacyDatasets),
    cache: clone(fx.datasetCache),
    seq: 0,
  };
}

export const db: Db = fresh();

export function resetDb(patch: Partial<Db> = {}) {
  Object.assign(db, fresh(), patch);
}

const B32 = "abcdefghijklmnopqrstuvwxyz234567";
export function newId(prefix: string): string {
  db.seq += 1;
  let n = db.seq * 7919 + 104729;
  let s = "";
  for (let i = 0; i < 10; i++) {
    s += B32[n % 32];
    n = Math.floor(n / 32) + i * 3;
  }
  return `${prefix}${s}`;
}

export function nowIso(): string {
  const d = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  return (
    `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}:` +
    `${pad(d.getSeconds())}+08:00`
  );
}

export function taskStamp(prefix: "st" | "bt"): string {
  db.seq += 1;
  const d = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  const hex = ((db.seq * 2654435761) >>> 0).toString(16).slice(-4).padStart(4, "0");
  return `${prefix}-${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}${pad(d.getSeconds())}-${hex}`;
}
