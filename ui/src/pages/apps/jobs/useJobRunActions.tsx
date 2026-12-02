import { useState } from "react";
import { useTranslation } from "react-i18next";
import { confirm, message } from "../../../ui-kit/feedback";
import { appJobsApi, type AppJobRun } from "../../../appJobsApi";
import { appErrorText } from "../appDisplay";

export type JobRunAction = "cancel" | "delete";

/**
 * useJobRunActions stops ("cancel": 停止执行) and deletes runs, each after a confirmation;
 * whether a run offers either is the server's (cancelable, deletable). A
 * refusal is the server's error in the reader's language, shown in the
 * confirmation, which stays open. busy names the run and action in flight.
 */
export function useJobRunActions(onChanged: (action: JobRunAction, run: AppJobRun) => void) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const [busy, setBusy] = useState<{ id: string; action: JobRunAction }>();

  const perform = async (action: JobRunAction, run: AppJobRun) => {
    setBusy({ id: run.id, action });
    try {
      if (action === "cancel") await appJobsApi.cancel(run.id);
      else await appJobsApi.remove(run.id);
      message.success(t(`runs.${action}Done`, { id: run.id }));
      onChanged(action, run);
    } catch (error) {
      throw new Error(appErrorText(tCommon, error));
    } finally {
      setBusy(undefined);
    }
  };

  const ask = (action: JobRunAction, run: AppJobRun) => {
    confirm({
      title: t(`runs.${action}Title`, { id: run.id }),
      content: <p>{t(`runs.${action}Content`)}</p>,
      okText: t(action === "cancel" ? "runs.cancelConfirm" : "runs.delete"),
      // Both end something for good; the dismiss button is the common "Cancel".
      okButtonProps: { danger: true },
      onOk: () => perform(action, run),
    });
  };

  return {
    busy,
    isBusy: (run: AppJobRun, action: JobRunAction) => busy?.id === run.id && busy.action === action,
    cancel: (run: AppJobRun) => ask("cancel", run),
    remove: (run: AppJobRun) => ask("delete", run),
  };
}
