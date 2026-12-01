import { taskActions } from "../api/endpoints/tasks";
import type { TaskActionsResponse, TaskSummary } from "../api/types";

/** `params.endpoint_ids` of `task.api_key_required` (array; a comma string is tolerated). */
export function endpointIdsOf(params: Record<string, unknown> | undefined): string[] {
  const v = params?.endpoint_ids;
  const list = Array.isArray(v) ? v.map(String) : String(v ?? "").split(",");
  return list.map((s) => s.trim()).filter(Boolean);
}

/** Per-run endpoints whose keys resuming these tasks needs (`api_key_endpoint_ids` of the summaries). */
export function keyEndpointsOf(tasks: Pick<TaskSummary, "needs_api_key" | "api_key_endpoint_ids">[]): string[] {
  return [...new Set(tasks.filter((t) => t.needs_api_key).flatMap((t) => t.api_key_endpoint_ids ?? []))];
}

/**
 * Bulk resume. `known` are the per-run endpoints the task summaries already name: their keys are asked
 * for before the first request. Tasks whose key is still missing come back with `task.api_key_required`
 * (params.endpoint_ids); ask once for all of those keys and retry just those tasks. Returns null when the
 * user cancels.
 */
export async function resumeWithKeys(
  ids: string[],
  askKeys: (endpointIds: string[]) => Promise<Record<string, string> | null>,
  known: string[] = [],
): Promise<TaskActionsResponse | null> {
  let initial: Record<string, string> = {};
  if (known.length) {
    const keys = await askKeys(known);
    if (keys === null) return null;
    initial = keys;
  }
  const first = await taskActions("resume", ids, initial);
  const needKey = first.results.filter((r) => !r.ok && r.error?.code === "task.api_key_required");
  if (!needKey.length) return first;
  const endpointIds = [...new Set(needKey.flatMap((r) => endpointIdsOf(r.error?.params)))];
  const keys = await askKeys(endpointIds);
  if (keys === null) return first;
  const retry = await taskActions(
    "resume",
    needKey.map((r) => r.task_id),
    { ...initial, ...keys },
  );
  const byId = new Map(retry.results.map((r) => [r.task_id, r]));
  return { results: first.results.map((r) => byId.get(r.task_id) ?? r) };
}
