import { useState } from "react";
import { useTranslation } from "react-i18next";
import { confirm, message } from "../../../ui-kit/feedback";
import { appJobsApi, type AppJobRun } from "../../../appJobsApi";
import { durationText } from "../../durationText";
import { appErrorText } from "../appDisplay";

export type JobRunAction = "cancel" | "delete" | "cancelGroup";

/**
 * useJobRunActions stops ("cancel": 停止执行) and deletes runs, and stops all
 * the runs of a run group that have not ended, each after a confirmation;
 * whether a run offers either is the server's (cancelable, deletable), and
 * a group offers its stop while its summary says runs have not ended. A
 * refusal is the server's error in the reader's language, shown in the
 * confirmation, which stays open. busy names the run and action in flight.
 */
export function useJobRunActions(onChanged: (action: JobRunAction, run?: AppJobRun) => void) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const [busy, setBusy] = useState<{ id: string; action: JobRunAction }>();

  const perform = async (action: "cancel" | "delete", run: AppJobRun) => {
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

  // What stopping does: a waiting run holds nothing and ends at once; any
  // other gets the job's grace period between SIGTERM and SIGKILL.
  const cancelContent = (run: AppJobRun) => {
    if (run.state === "waiting") return t("runs.cancelContentWaiting");
    if (!run.cancel_grace_seconds) return t("runs.cancelContent");
    return t("runs.cancelContentGrace", { duration: durationText((key, options) => t(key, options), run.cancel_grace_seconds, "exact") });
  };

  const ask = (action: "cancel" | "delete", run: AppJobRun) => {
    confirm({
      title: t(`runs.${action}Title`, { id: run.id }),
      content: <p>{action === "cancel" ? cancelContent(run) : t("runs.deleteContent")}</p>,
      okText: t(action === "cancel" ? "runs.cancelConfirm" : "runs.delete"),
      // Both end something for good; the dismiss button is the common "Cancel".
      okButtonProps: { danger: true },
      onOk: () => perform(action, run),
    });
  };

  const performGroup = async (instanceID: string, group: string) => {
    setBusy({ id: group, action: "cancelGroup" });
    try {
      const outcome = await appJobsApi.cancelGroup(instanceID, group);
      message.success(t("runs.group.cancelDone", { group, count: outcome.canceled.length }));
      onChanged("cancelGroup");
    } catch (error) {
      throw new Error(appErrorText(tCommon, error));
    } finally {
      setBusy(undefined);
    }
  };

  return {
    busy,
    isBusy: (run: AppJobRun, action: "cancel" | "delete") => busy?.id === run.id && busy.action === action,
    isBusyGroup: (group: string) => busy?.id === group && busy.action === "cancelGroup",
    cancel: (run: AppJobRun) => ask("cancel", run),
    remove: (run: AppJobRun) => ask("delete", run),
    cancelGroup: (instanceID: string, group: string) => {
      confirm({
        title: t("runs.group.cancelTitle", { group }),
        content: <p>{t("runs.group.cancelContent")}</p>,
        okText: t("runs.group.stop"),
        okButtonProps: { danger: true },
        onOk: () => performGroup(instanceID, group),
      });
    },
  };
}
