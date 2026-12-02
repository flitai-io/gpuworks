// Client for the task center (GET /api/v1/tasks): one list of the work the
// platform runs for someone, across kinds. "submitted" is what a person
// started (job runs, batches, evaluation runs); "system" is the platform's
// own (model transfers, image transfers, agent upgrades, network tests) and
// is for administrators. The server computes every phase, label and offered
// action; the table of requests below only says which route an action of a
// kind goes to. The wire types mirror internal/server/api/dto/tasks.go.
import { getJSON, sendJSON } from "./api";

export type TaskCategory = "submitted" | "system";
export type TaskPhase = "pending" | "running" | "stopping" | "ended";
export type TaskOutcome = "succeeded" | "failed" | "canceled";
export type TaskAction = "open" | "cancel" | "retry" | "delete";

/** A label in both console languages. */
export interface LocalizedLabel {
  en: string;
  zh: string;
}

/** The phases the filter offers, in lifecycle order. */
export const TASK_PHASES: readonly TaskPhase[] = ["pending", "running", "stopping", "ended"];

export interface TaskParent {
  kind: string;
  id: string;
  name: string;
}

export interface TaskFailure {
  code: string;
  params?: Record<string, unknown>;
  message: string;
}

export interface TaskProgress {
  done: number;
  total: number;
  /** What is counted: requests, bytes, points, nodes. */
  unit: string;
}

export interface TaskResult {
  verdict: "pass" | "warn" | "fail";
  headline: { label: LocalizedLabel; value: number; unit: string } | null;
}

export interface TaskCard {
  node_uuid: string;
  gpu_index: number;
}

export interface Task {
  kind: string;
  kind_label: LocalizedLabel;
  id: string;
  title: string;
  /** Where the task's own page is. */
  link: string;
  parent: TaskParent | null;
  node_uuid: string;
  node_name: string;
  phase: TaskPhase;
  /** The kind's own state word, kept for what the phase does not say. */
  state_raw: string;
  state_label: LocalizedLabel;
  /** How an ended task ended; null while it has not. */
  outcome: TaskOutcome | null;
  failure: TaskFailure | null;
  progress: TaskProgress | null;
  result: TaskResult | null;
  cards: TaskCard[];
  /** The run group of a job run; "" when it has none and for every other kind. */
  group: string;
  /** Who created it, when its owner records that. */
  created_by: { id: number; username: string } | null;
  created_at: string;
  started_at: string | null;
  ended_at: string | null;
  /** What the server lets the caller do with the task. */
  actions: TaskAction[];
}

export interface TaskKind {
  kind: string;
  label: LocalizedLabel;
}

export interface TaskList {
  items: Task[];
  /** Opaque cursor of the next page; empty at the end. */
  next: string;
  /** The kinds this category offers the caller. */
  kinds: TaskKind[];
  /** Kinds the server could not read this time: the list is incomplete. */
  unavailable: string[];
}

export interface TaskQuery {
  category?: TaskCategory;
  kind?: string[];
  phase?: string[];
  node?: string;
  q?: string;
  /** A run group's name: only the job runs of the groups of that name. */
  group?: string;
  since?: string;
  limit?: number;
  cursor?: string;
}

/** The query string of a list request: only what is set, repeatable filters comma separated. */
export function taskQueryString(query: TaskQuery): string {
  const params = new URLSearchParams();
  params.set("category", query.category ?? "submitted");
  if (query.kind?.length) params.set("kind", query.kind.join(","));
  if (query.phase?.length) params.set("phase", query.phase.join(","));
  if (query.node) params.set("node", query.node);
  const q = query.q?.trim();
  if (q) params.set("q", q);
  // Not validated here: a name that is no group name is the server's 400.
  const group = query.group?.trim();
  if (group) params.set("group", group);
  if (query.since) params.set("since", query.since);
  if (query.limit) params.set("limit", String(query.limit));
  if (query.cursor) params.set("cursor", query.cursor);
  return params.toString();
}

/** A task's request for an action that changes something: the route of its kind. */
export interface TaskRequest {
  method: "POST" | "DELETE";
  path: string;
}

const part = encodeURIComponent;

/**
 * taskRequest is where cancel and delete go for a task's kind, or null when
 * the kind has no such route (the action is then not offered). Routing only:
 * whether the action is allowed is the task's `actions`.
 */
export function taskRequest(action: "cancel" | "delete", task: Pick<Task, "kind" | "id" | "node_uuid" | "parent">): TaskRequest | null {
  const id = part(task.id);
  if (action === "cancel") {
    switch (task.kind) {
      case "app_job_run": return { method: "POST", path: `/api/v1/app-job-runs/${id}/cancel` };
      case "batch": return { method: "POST", path: `/api/v1/batches/${id}/cancel` };
      case "benchmark_run": return { method: "POST", path: `/api/v1/benchmarks/${id}/cancel` };
      case "agent_upgrade": return { method: "POST", path: `/api/v1/agent-upgrades/${id}/stop` };
      case "image_transfer":
        return task.parent && task.node_uuid ? { method: "POST", path: `/api/v1/images/${part(task.parent.id)}/nodes/${part(task.node_uuid)}/cancel` } : null;
      default: return null;
    }
  }
  switch (task.kind) {
    case "app_job_run": return { method: "DELETE", path: `/api/v1/app-job-runs/${id}` };
    case "benchmark_run": return { method: "DELETE", path: `/api/v1/benchmarks/${id}` };
    default: return null;
  }
}

/** Where a task's retry goes: only a job run has one, its own page with the form open to run again. */
export function taskRetryPath(task: Pick<Task, "kind" | "id">): string | null {
  return task.kind === "app_job_run" ? `/tasks/job-runs/${part(task.id)}?again=1` : null;
}

/** A label in the console's language; English when that language is missing. */
export function localizedLabel(label: LocalizedLabel | null | undefined, language: string): string {
  if (!label) return "";
  return (language.startsWith("zh") ? label.zh : label.en) || label.en || label.zh;
}

export const tasksApi = {
  list: (query: TaskQuery, signal?: AbortSignal) => getJSON<TaskList>(`/api/v1/tasks?${taskQueryString(query)}`, signal),
  /** Sends a task's cancel or delete to its kind's route. */
  send: (request: TaskRequest) => sendJSON<unknown>(request.method, request.path),
};
