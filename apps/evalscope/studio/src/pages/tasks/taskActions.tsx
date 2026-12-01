import { App } from "antd";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { StudioApiError } from "../../api/client";
import { withBase } from "../../basePath";
import { cloneTask, deleteTask, rerunTask, resumeTask, stopTask } from "../../api/endpoints/tasks";
import { useInvalidateTasks } from "../../api/hooks/queries";
import type { TaskSummary } from "../../api/types";
import { useApiKeyPrompt } from "../../components/ApiKeyPrompt";
import { errorText } from "../../components/ErrorAlert";
import { endpointIdsOf } from "../../utils/resume";

/** Keys for the task's per-run endpoints, asked for up front (null when the user cancels). */
async function upfrontKeys(
  ids: string[] | undefined,
  have: Record<string, string>,
  askKeys: (ids: string[]) => Promise<Record<string, string> | null>,
): Promise<Record<string, string> | null> {
  const need = (ids ?? []).filter((id) => !have[id]);
  if (!need.length) return have;
  const keys = await askKeys(need);
  return keys === null ? null : { ...have, ...keys };
}

/** Run `fn(keys)`; if the server asks for per-run keys, prompt once and retry. */
export async function withKeys<T>(
  fn: (keys: Record<string, string>) => Promise<T>,
  askKeys: (ids: string[]) => Promise<Record<string, string> | null>,
  initial: Record<string, string> = {},
): Promise<T | null> {
  try {
    return await fn(initial);
  } catch (e) {
    if (e instanceof StudioApiError && e.code === "task.api_key_required") {
      const keys = await askKeys(endpointIdsOf(e.params));
      if (!keys) return null;
      return await fn({ ...initial, ...keys });
    }
    throw e;
  }
}

export function reportUrl(taskId: string, outputsDir: string | undefined) {
  return withBase(
    `/api/v1/reports/runs/${encodeURIComponent(taskId)}/html?root_path=${encodeURIComponent(outputsDir ?? "/data/instance/outputs")}`,
  );
}

/** Single-task actions shared by the list rows and the detail header. */
export function useTaskActions() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const invalidate = useInvalidateTasks();
  const [keyPrompt, askKeys] = useApiKeyPrompt();

  const run = async <T,>(task: Pick<TaskSummary, "task_id">, fn: () => Promise<T>, ok: string) => {
    try {
      const v = await fn();
      if (v !== null) message.success(ok);
      return v;
    } catch (e) {
      message.error(errorText(e));
      return null;
    } finally {
      invalidate(task.task_id);
    }
  };

  return {
    keyPrompt,
    stop: (task: TaskSummary) => run(task, () => stopTask(task.task_id), t("tasks:toast.stopping")),
    resume: async (task: TaskSummary, rerunReview = false, keys: Record<string, string> = {}) => {
      const initial = task.needs_api_key ? await upfrontKeys(task.api_key_endpoint_ids, keys, askKeys) : keys;
      if (initial === null) return null;
      return run(
        task,
        () => withKeys((k) => resumeTask(task.task_id, { api_keys: k, rerun_review: rerunReview }), askKeys, initial),
        t("tasks:toast.resumed"),
      );
    },
    rerun: async (task: TaskSummary) => {
      const initial = await upfrontKeys(task.api_key_endpoint_ids, {}, askKeys);
      if (initial === null) return;
      const res = await run(
        task,
        () => withKeys((k) => rerunTask(task.task_id, { api_keys: k }), askKeys, initial),
        t("tasks:toast.rerun"),
      );
      if (res) navigate(`/tasks/${res.tasks[0].task_id}`);
    },
    clone: async (task: TaskSummary) => {
      const res = await run(task, () => cloneTask(task.task_id), t("tasks:toast.cloned"));
      if (res) navigate(`/templates/${res.draft_id}`);
    },
    remove: async (task: TaskSummary, after?: () => void) => {
      const res = await run(task, () => deleteTask(task.task_id).then(() => true), t("tasks:toast.deleted"));
      if (res) after?.();
    },
  };
}
