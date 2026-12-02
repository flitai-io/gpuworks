import { useTranslation } from "react-i18next";
import { Notice } from "../../../ui-kit/Notice";
import { CheckStatusBadge } from "../../../checkStatus";
import type { AppJobResult, AppJobRun } from "../../../appJobsApi";
import AppJobResultChecks from "./AppJobResultChecks";
import { headlineText } from "./jobRunDisplay";

/** The verdict of a result, its headline figure, and a note when the verdict disagrees with the exit code. */
function Verdict({ result }: { result: AppJobResult }) {
  const { t, i18n } = useTranslation("appJobs");
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-3">
        <span className="text-fg-muted">{t("result.verdict")}</span>
        <CheckStatusBadge status={result.verdict} />
        {result.headline && <span className="font-medium">{headlineText(i18n.language, result.headline)}</span>}
      </div>
      {!result.consistent && <Notice tone="warning" title={t("result.inconsistent")} />}
    </div>
  );
}

/**
 * AppJobRunResult is what the run's job reported: the verdict and its headline
 * figure, a note when the verdict disagrees with the exit code (the run still
 * succeeded or failed by the exit code), the result files the platform did
 * not take, and the checks. A run on one node has one table of checks; a run
 * over several nodes has one per rank, since the run's own result carries
 * none (the verdict is the worst rank's, the headline rank 0's). Texts of the
 * job are shown in the reader's language as the job gives them.
 */
export default function AppJobRunResult({ run }: { run: Pick<AppJobRun, "result" | "ranks" | "result_warnings"> }) {
  const { t } = useTranslation("appJobs");
  const several = run.ranks.length > 1;
  const warnings = run.result_warnings ?? [];
  const ranked = several ? run.ranks.filter((rank) => rank.result !== null) : [];
  if (!run.result && warnings.length === 0) return null;
  return (
    <section aria-label={t("result.title")} className="flex flex-col gap-3">
      <h3 className="font-semibold">{t("result.title")}</h3>
      {run.result && <Verdict result={run.result} />}
      {warnings.length > 0 && (
        <Notice tone="warning" title={t("result.warnings")}>
          <ul className="flex flex-col gap-1">
            {warnings.map((warning, index) => {
              const reason = String(warning.params?.reason ?? "");
              const path = String(warning.params?.path ?? "");
              const detail = [reason ? t(`result.reason.${reason}`, { defaultValue: reason }) : "", path].filter((part) => part !== "").join(": ");
              return <li key={index}>{t(`resultWarning.${warning.code}`, { ...warning.params, detail, defaultValue: warning.message || warning.code })}</li>;
            })}
          </ul>
        </Notice>
      )}
      {run.result && !several && <AppJobResultChecks checks={run.result.checks ?? []} label={t("result.checks")} />}
      {ranked.map((rank) => {
        const title = rank.rank === 0 ? t("runForm.rankMaster") : t("runForm.rank", { rank: rank.rank });
        return (
          <section key={rank.rank} aria-label={t("result.ofRank", { rank: rank.rank })} className="flex flex-col gap-2">
            <h4 className="font-medium">{title} · {rank.node_name || rank.node_uuid}</h4>
            {rank.result && <Verdict result={rank.result} />}
            {rank.result && <AppJobResultChecks checks={rank.result.checks ?? []} label={t("result.checksOfRank", { rank: rank.rank })} />}
          </section>
        );
      })}
    </section>
  );
}
