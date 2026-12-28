import AlertCircle from "@hugeicons/core-free-icons/AlertCircleIcon";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Tooltip } from "../../components/ui/tooltip";
import { createHugeIcon } from "../../lib/huge-icon";
import { Progress } from "../../ui-kit/Progress";
import type { Storage, StorageNodeStatus } from "../../storageTypes";
import { storageReasonText, storageStateLabel } from "../../storageDisplay";
import { nodeRowName } from "../../nodeDisplay";

const previewLimit = 5;
const AlertIcon = createHugeIcon(AlertCircle);

/** "node-47: failed · nfs client missing" */
export function problemLine(t: TFunction, status: StorageNodeStatus): string {
  const reason = status.reason ? storageReasonText(t, status.reason) : "";
  const detail = [reason, status.message].filter(Boolean).join(" · ");
  const head = `${nodeRowName(status)}: ${storageStateLabel(t, status.state)}`;
  return detail ? `${head} · ${detail}` : head;
}

/**
 * A storage's problem nodes split in two: nodes that are offline say nothing
 * about the storage, nodes that are online but not ready do.
 */
export function splitProblems(problems: StorageNodeStatus[]): { offline: StorageNodeStatus[]; failing: StorageNodeStatus[] } {
  return {
    offline: problems.filter((p) => p.state === "offline"),
    failing: problems.filter((p) => p.state !== "offline"),
  };
}

/** The first few problem nodes of a storage as lines of text, with a count of the rest. */
export function problemLines(t: TFunction, problems: StorageNodeStatus[]): string[] {
  const lines = problems.slice(0, previewLimit).map((status) => problemLine(t, status));
  if (problems.length > previewLimit) lines.push(t("health.more", { ns: "storage", count: problems.length - previewLimit }));
  return lines;
}

/**
 * How many of the nodes a storage applies to have it ready, a small bar, and a
 * warning mark whose tooltip names the nodes that do not.
 */
export default function StorageNodeHealth({ storage }: { storage: Storage }) {
  const { t } = useTranslation("storage");
  const { total, ready, problems } = storage.nodes;
  if (total === 0) return <span className="text-fg-muted">{t("health.none")}</span>;
  const { offline, failing } = splitProblems(problems);
  const online = total - offline.length;
  const text = problemLines(t, failing).join("\n");
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <span>{online > 0 ? t("health.summary", { ready, total: online }) : t("health.allOffline")}</span>
      {online > 0 && <span className={ready === online ? "inline-block w-16 [&>div>div]:bg-success-strong" : "inline-block w-16"}><Progress value={Math.round((ready / online) * 100)} label={t("list.column.nodes")} /></span>}
      {failing.length > 0 && (
        <Tooltip content={<span className="whitespace-pre-line">{text}</span>}>
          <span role="img" aria-label={t("health.problems", { count: failing.length })} tabIndex={0} className="inline-flex cursor-help rounded-full align-middle" style={{ color: "var(--warning)" }}>
            <AlertIcon size={16} strokeWidth={2} aria-hidden="true" />
          </span>
        </Tooltip>
      )}
      {offline.length > 0 && <span className="text-fg-muted">{t("health.offline", { count: offline.length })}</span>}
    </span>
  );
}
