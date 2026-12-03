import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Notice } from "../../../ui-kit/Notice";
import type { AppJobRun, AppJobRunFailure } from "../../../appJobsApi";
import { reasonInWords } from "./jobRunErrors";

// A waiting run (created with a wait, holding nothing until its cards are
// free): why it cannot claim them now, as the server says it. The server
// keeps no position in the queue, so none is shown.

/**
 * Why a waiting run cannot claim its cards, from the server's code and
 * values: a card held by something (job, instance, foreign), one that cannot
 * take work now (unusable), a card
 * an earlier waiting run wants (queued), or too few idle cards; a run over
 * several nodes names the rank. null (its turn comes with the next pass)
 * says so.
 */
export function waitReasonText(t: TFunction, reason: AppJobRunFailure | null, several = false): string {
  if (!reason) return t("waiting.nextPass", { ns: "appJobs" });
  const params = reason.params ?? {};
  let text: string;
  if (reason.code === "APP_JOB_CARD_BUSY" && (params.reason === "queued" || params.reason === "unusable")) {
    text = t(`waiting.reason.${params.reason}`, { ns: "appJobs", ...params });
  } else if (reason.code === "APP_JOB_CARD_BUSY") {
    const holder = t(`waiting.holder.${params.reason}`, { ns: "appJobs", defaultValue: params.reason ?? "" });
    text = t("waiting.reason.busy", { ns: "appJobs", ...params, holder });
  } else if (reason.code === "APP_JOB_CARDS_SHORT") {
    text = t("waiting.reason.short", { ns: "appJobs", ...params });
  } else {
    text = t(`apiError.${reason.code}`, { ns: "common", ...reasonInWords(t, reason.code, params), defaultValue: reason.message || reason.code });
  }
  return several && params.rank !== undefined ? t("waiting.ofRank", { ns: "appJobs", rank: params.rank, reason: text }) : text;
}

/** JobRunWaiting is the notice of a waiting run (its state badge says it waits): why it cannot have its GPUs yet. */
export default function JobRunWaiting({ run }: { run: Pick<AppJobRun, "wait_reason" | "ranks"> }) {
  const { t } = useTranslation("appJobs");
  return <Notice tone="info" title={waitReasonText(t, run.wait_reason, run.ranks.length > 1)} />;
}
