import { useTranslation } from "react-i18next";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { CheckStatusBadge } from "../../../checkStatus";
import type { AppJobResult, AppJobResultCheck } from "../../../appJobsApi";
import { appText } from "../appDisplay";
import { formatFigure, headlineText } from "./jobRunDisplay";

/** What a check looked at: a card by its index, any other entity by its kind. */
function entityText(t: (key: string, options?: Record<string, unknown>) => string, check: AppJobResultCheck): string {
  if (!check.entity) return "—";
  return check.entity.kind === "gpu" ? t("result.gpu", { index: check.entity.gpu_index }) : check.entity.kind;
}

/**
 * AppJobRunResult is what the run's job reported: the verdict and its
 * headline figure, then each check with what it looked at, its status, why
 * it is not a pass (the code, in the reader's language when the console has
 * it) and the figures it measured. Texts of the job are shown in the
 * reader's language as the job gives them.
 */
export default function AppJobRunResult({ result }: { result: AppJobResult }) {
  const { t, i18n } = useTranslation("appJobs");
  const checks = result.checks ?? [];
  return (
    <section aria-label={t("result.title")} className="flex flex-col gap-3">
      <h3 className="font-semibold">{t("result.title")}</h3>
      <div className="flex flex-wrap items-center gap-3">
        <CheckStatusBadge status={result.verdict} />
        {result.headline && <span className="font-medium">{headlineText(i18n.language, result.headline)}</span>}
      </div>
      {checks.length > 0 && (
        <div className="overflow-x-auto">
          <Table size="sm" aria-label={t("result.checks")}>
            <TableHeader>
              <TableRow>
                <TableHead>{t("result.columns.entity")}</TableHead>
                <TableHead>{t("result.columns.check")}</TableHead>
                <TableHead>{t("result.columns.status")}</TableHead>
                <TableHead>{t("result.columns.metrics")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {checks.map((check, index) => (
                <TableRow key={`${check.id}-${check.entity?.gpu_index ?? index}`}>
                  <TableCell>{entityText(t, check)}</TableCell>
                  <TableCell>
                    <div className="flex min-w-0 flex-col">
                      <span>{appText(i18n.language, check.title, check.id)}</span>
                      {check.status !== "pass" && check.code && (
                        <span className="text-label text-fg-muted">{t(`apiError.${check.code}`, { ns: "common", ...check.params, defaultValue: check.code })}</span>
                      )}
                    </div>
                  </TableCell>
                  <TableCell><CheckStatusBadge status={check.status} /></TableCell>
                  <TableCell>
                    {(check.metrics ?? []).length === 0 ? "—" : (
                      <ul className="flex flex-col gap-0.5">
                        {(check.metrics ?? []).map((metric) => (
                          <li key={metric.name}>{[metric.name, formatFigure(i18n.language, metric.value), metric.unit].filter((part) => part !== "").join(" ")}</li>
                        ))}
                      </ul>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  );
}
