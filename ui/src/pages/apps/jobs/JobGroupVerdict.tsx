import { useTranslation } from "react-i18next";
import { CheckStatusBadge, checkStatuses } from "../../../checkStatus";
import type { AppJobRunGroup } from "../../../appJobsApi";

/** The verdicts with how many ended runs reported each, in the check statuses' order; one the console does not know follows. */
function countedVerdicts(verdicts: Record<string, number>): [string, number][] {
  const order: readonly string[] = checkStatuses;
  const known = order.filter((verdict) => (verdicts[verdict] ?? 0) > 0);
  const others = Object.keys(verdicts).filter((verdict) => !order.includes(verdict) && verdicts[verdict] > 0).sort();
  return [...known, ...others].map((verdict) => [verdict, verdicts[verdict]]);
}

/**
 * JobGroupVerdict is a run group's result as the server summed it up: the
 * worst verdict of its ended runs and how many reported each ("pass 3 · warn
 * 1"); nothing while none reported a result (verdict "").
 */
export default function JobGroupVerdict({ summary }: { summary: Pick<AppJobRunGroup, "group" | "verdict" | "verdicts"> }) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  if (!summary.verdict) return null;
  const counts = countedVerdicts(summary.verdicts ?? {})
    .map(([verdict, count]) => t("runs.group.verdictCount", { verdict: tCommon(`checkStatus.${verdict}`, { defaultValue: verdict }), count }))
    .join(" · ");
  return (
    <span role="group" aria-label={t("runs.group.verdicts", { group: summary.group })} className="inline-flex min-w-0 flex-wrap items-center gap-1.5">
      <CheckStatusBadge status={summary.verdict} />
      {counts && <span className="text-label text-fg-muted">{counts}</span>}
    </span>
  );
}
