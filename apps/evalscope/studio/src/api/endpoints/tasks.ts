// Tasks and their results (per instance).
import { buildQuery, request, studioUrl } from "../client";
import type {
  CompareResponse,
  CompareSamplesResponse,
  CreateTasksRequest,
  CreateTasksResponse,
  DraftCreated,
  ResultsResponse,
  SampleItem,
  SamplesQuery,
  SamplesResponse,
  TaskAction,
  TaskActionsResponse,
  TaskDetail,
  TaskListResponse,
  TaskLog,
  TaskProgress,
  TaskStatus,
  TaskSummary,
} from "../types";

const enc = encodeURIComponent;

export type TaskQuery = {
  status?: TaskStatus[];
  model?: string;
  endpoint_id?: string;
  benchmark?: string;
  batch_id?: string;
  suite_id?: string;
  q?: string;
  sort?: string;
  page?: number;
  page_size?: number;
};

export const listTasks = (q: TaskQuery = {}) => request<TaskListResponse>("GET", `/tasks${buildQuery(q)}`);
export function createTasks(body: CreateTasksRequest & { start: true }): Promise<CreateTasksResponse>;
export function createTasks(body: CreateTasksRequest & { start: false }): Promise<DraftCreated>;
export function createTasks(body: CreateTasksRequest) {
  return request<CreateTasksResponse | DraftCreated>("POST", "/tasks", body);
}
export const getTask = (id: string) => request<TaskDetail>("GET", `/tasks/${enc(id)}`);
export const getTaskProgress = (id: string) => request<TaskProgress>("GET", `/tasks/${enc(id)}/progress`);
export const getTaskLog = (id: string, q: { start_line?: number; page?: number } = {}) =>
  request<TaskLog>("GET", `/tasks/${enc(id)}/log${buildQuery(q)}`);
export const stopTask = (id: string) => request<TaskSummary>("POST", `/tasks/${enc(id)}/stop`);
export const resumeTask = (id: string, body: { api_keys: Record<string, string>; rerun_review: boolean }) =>
  request<TaskSummary>("POST", `/tasks/${enc(id)}/resume`, body);
export const rerunTask = (id: string, body: { api_keys: Record<string, string> } = { api_keys: {} }) =>
  request<CreateTasksResponse>("POST", `/tasks/${enc(id)}/rerun`, body);
export const cloneTask = (id: string) => request<DraftCreated>("POST", `/tasks/${enc(id)}/clone`);
export const deleteTask = (id: string) => request<void>("DELETE", `/tasks/${enc(id)}`);
export const taskActions = (action: TaskAction, task_ids: string[], api_keys: Record<string, string> = {}) =>
  request<TaskActionsResponse>("POST", "/tasks/actions", { action, task_ids, api_keys });

export const getResults = (id: string) => request<ResultsResponse>("GET", `/tasks/${enc(id)}/results`);
export const listSamples = (id: string, q: SamplesQuery) =>
  request<SamplesResponse>("GET", `/tasks/${enc(id)}/samples${buildQuery(q)}`);
export const getSample = (id: string, benchmark: string, subset: string, index: number) =>
  request<SampleItem>("GET", `/tasks/${enc(id)}/samples/${enc(benchmark)}/${enc(subset)}/${index}`);

export const taskExportUrl = (
  id: string,
  q: { what: "summary" | "samples"; benchmark?: string; subset?: string; only_wrong?: boolean },
) => studioUrl(`/tasks/${enc(id)}/export.csv${buildQuery(q)}`);

export const getCompare = (tasks: string[]) => request<CompareResponse>("GET", `/compare${buildQuery({ tasks })}`);
export const getCompareSamples = (q: {
  tasks: string[];
  benchmark: string;
  subset?: string;
  diff?: "all" | "disagree" | "all_wrong" | "all_right";
  page?: number;
  page_size?: number;
}) => request<CompareSamplesResponse>("GET", `/compare/samples${buildQuery(q)}`);
export const compareExportUrl = (tasks: string[]) => studioUrl(`/compare/export.csv${buildQuery({ tasks })}`);
