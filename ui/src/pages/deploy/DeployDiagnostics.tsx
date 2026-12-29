import CopyButton from "../../components/CopyButton";
import { useTranslation } from "react-i18next";
import { CheckStatusBadge } from "../../checkStatus";
import type { DiagnosticCheck, DiagnosticReport } from "../../diagnosticChecks";
import { diagnosticMessageText } from "./deployDiagnosticText";

const observers = new Set(["control_plane", "agent_report", "management_node"]);

function objectLabel(params: Record<string, unknown>, names: string[]): string {
  for (const name of names) {
    const value = params[name];
    if (typeof value === "string" && value.trim()) return value;
    if (typeof value === "number" && Number.isFinite(value)) return String(value);
  }
  return "";
}

function resourceID(value: unknown): number | undefined {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0 ? value : undefined;
}

/** This renders server decisions; it never reruns selection or starts a probe. */
export default function DeployDiagnostics({ report, requestId }: { report?: DiagnosticReport; requestId?: string }) {
  const { t } = useTranslation("deploy");
  const { t: tCommon } = useTranslation("common");
  if (!report?.checks.length && !requestId) return null;
  const text = (check: DiagnosticCheck) => diagnosticMessageText(t, tCommon, check.message);
  return (
    <div style={{ width: "100%" }} className="inline-flex flex-col gap-2">
      {requestId && <span className="text-fg-muted">{t("diagnostics.request", { id: requestId })} <CopyButton
        text={requestId}
        label={t("common:copy.code")}
        size="xs"
      /></span>}
      {!!report?.checks.length && (
        <details open={report.checks.some((check) => check.status === "fail" || (check.status === "skip" && !!check.blocked_by?.length))}>
          <summary style={{ cursor: "pointer" }}>{t("diagnostics.title", { count: report.checks.length })}</summary>
          <ul style={{ paddingInlineStart: 20, marginBottom: 0 }}>
            {report.checks.map((check) => {
              const params = check.message.params ?? {};
              const observer = observers.has(String(params.observer)) ? String(params.observer) : "unknown";
              const objects = [
                ["node", objectLabel(params, ["node", "node_name", "node_uuid", "node_id"])],
                ["storage", objectLabel(params, ["storage", "storage_name", "storage_id"])],
                ["model", objectLabel(params, ["model", "model_name", "model_id"])],
              ].filter(([, name]) => name);
              const dependencies = (check.blocked_by ?? []).map((id) => report.checks.find((item) => item.id === id)).filter((item): item is DiagnosticCheck => Boolean(item));
              return (
                <li key={check.id} style={{ marginBlock: 8 }}>
                  <CheckStatusBadge status={check.status} />{" "}
                  <span>{text(check)}</span>
                  {objects.length > 0 && <div><span className="text-fg-muted">{objects.map(([kind, name]) => t(`diagnostics.object.${kind}`, { name })).join(" · ")}</span></div>}
                  <div><span className="text-fg-muted">{t(`diagnostics.observer.${observer}`)}</span></div>
                  <span className="inline-flex items-center gap-2">
                    {resourceID(params.storage_id) && <a
                      href={`/storage?storage=${resourceID(params.storage_id)}`}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="text-fg-brand"
                    >{t("diagnostics.storageAction")}</a>}
                    {resourceID(params.model_id) && <a
                      href={`/models?detail=${resourceID(params.model_id)}`}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="text-fg-brand"
                    >{t("diagnostics.modelAction")}</a>}
                  </span>
                  {check.blocked_by?.length ? <div><span className="text-fg-muted">{t("diagnostics.blockedBy", { checks: dependencies.length ? dependencies.map(text).join("; ") : t("diagnostics.missingDependency") })}</span></div> : null}
                </li>
              );
            })}
          </ul>
          {report.truncated && <span className="text-fg-warning">{t("diagnostics.truncated")}</span>}
        </details>
      )}
    </div>
  );
}
