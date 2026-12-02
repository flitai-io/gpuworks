import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { CheckStatusBadge } from "../../../checkStatus";
import type { AppJobResultCheck } from "../../../appJobsApi";
import { appText } from "../appDisplay";
import { formatFigure } from "./jobRunDisplay";

/** What a check is about: a card by its index, a node or a link by its kind, "—" when it names nothing. */
function entityText(t: TFunction, check: AppJobResultCheck): string {
  const entity = check.entity;
  if (!entity) return "—";
  if (entity.kind === "gpu") return entity.gpu_index === null ? t("result.entity.gpuAny") : t("result.gpu", { index: entity.gpu_index });
  return t(`result.entity.${entity.kind}`, { defaultValue: entity.kind });
}

/** The check's code in the reader's language when the console has text for it, else the code as the app wrote it. */
function codeText(t: TFunction, check: AppJobResultCheck): string {
  if (!check.code) return "—";
  return t(`apiError.${check.code}`, { ns: "common", ...check.params, defaultValue: check.code });
}

/**
 * AppJobResultChecks is the checks of one result file, a row each: what the
 * check is about (the node, or a card by its device index), its title in the
 * reader's language (its id when the app gave none), its status, its code
 * and the figures it measured. label names the table.
 */
export default function AppJobResultChecks({ checks, label }: { checks: AppJobResultCheck[]; label: string }) {
  const { t, i18n } = useTranslation("appJobs");
  if (checks.length === 0) return null;
  return (
    <div className="overflow-x-auto">
      <Table size="sm" aria-label={label}>
        <TableHeader>
          <TableRow>
            <TableHead>{t("result.columns.entity")}</TableHead>
            <TableHead>{t("result.columns.check")}</TableHead>
            <TableHead>{t("result.columns.status")}</TableHead>
            <TableHead>{t("result.columns.code")}</TableHead>
            <TableHead>{t("result.columns.metrics")}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {checks.map((check, index) => (
            <TableRow key={`${check.id}-${index}`}>
              <TableCell>{entityText(t, check)}</TableCell>
              <TableCell>{appText(i18n.language, check.title, check.id)}</TableCell>
              <TableCell><CheckStatusBadge status={check.status} /></TableCell>
              <TableCell>{check.code ? <span className="break-words">{codeText(t, check)}</span> : "—"}</TableCell>
              <TableCell>
                {(check.metrics ?? []).length === 0 ? "—" : (
                  <ul className="flex flex-col gap-0.5">
                    {check.metrics.map((metric) => (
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
  );
}
