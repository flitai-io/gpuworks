// Fixtures for the task center tests: JSON shaped as GET /api/v1/tasks
// answers (internal/server/api/dto/tasks.go), field for field.
import type { Task, TaskKind, TaskList } from "../../src/tasksApi.ts";

export const KINDS: TaskKind[] = [
  { kind: "app_job_run", label: { en: "Job run", zh: "任务执行" } },
  { kind: "batch", label: { en: "Batch", zh: "批处理任务" } },
  { kind: "benchmark_run", label: { en: "Evaluation run", zh: "评测运行" } },
];

export const SYSTEM_KINDS: TaskKind[] = [
  { kind: "image_transfer", label: { en: "Image transfer", zh: "镜像传输" } },
  { kind: "agent_upgrade", label: { en: "Agent upgrade", zh: "Agent 升级" } },
];

/** A running job run on node gpu-a, card 0; over overrides any field. */
export function task(over: Partial<Task> = {}): Task {
  return {
    kind: "app_job_run", kind_label: { en: "Job run", zh: "任务执行" },
    id: "jobrun-0123456789ab", title: "acceptance / gpu-burn", link: "/tasks/job-runs/jobrun-0123456789ab",
    parent: { kind: "app_instance", id: "inst-1", name: "acceptance-1" },
    node_uuid: "n-1", node_name: "gpu-a",
    phase: "running", state_raw: "running", state_label: { en: "Running", zh: "运行中" },
    outcome: null, failure: null, progress: null, result: null,
    cards: [{ node_uuid: "n-1", gpu_index: 0 }], group: "",
    created_by: null, created_at: "2026-12-02T08:00:00Z", started_at: "2026-12-02T08:00:05Z", ended_at: null,
    actions: ["open", "cancel"],
    ...over,
  };
}

export function ended(over: Partial<Task> = {}): Task {
  return task({
    id: "jobrun-ended0000001", title: "acceptance / memtest", link: "/tasks/job-runs/jobrun-ended0000001",
    phase: "ended", state_raw: "succeeded", state_label: { en: "Succeeded", zh: "已成功" }, outcome: "succeeded",
    ended_at: "2026-12-02T08:05:05Z", actions: ["open", "retry", "delete"], ...over,
  });
}

export function answer(items: Task[], over: Partial<TaskList> = {}): TaskList {
  return { items, next: "", kinds: KINDS, unavailable: [], ...over };
}
