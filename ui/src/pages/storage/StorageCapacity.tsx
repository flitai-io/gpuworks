import { useTranslation } from "react-i18next";
import { Progress } from "../../ui-kit/Progress";
import { usedPercent } from "../../storageDisplay";
import { formatBytes } from "../../format";

/**
 * A used/total bar for a volume with a one-line figure under it; a dash when
 * nothing was reported. `compact` keeps it to a table cell.
 */
export default function StorageCapacity({ total, available, compact = false, label }: {
  total?: number;
  available?: number;
  compact?: boolean;
  /** Accessible name of the bar, e.g. which disk it measures. */
  label?: string;
}) {
  const { t } = useTranslation("storage");
  if (!total) return <span className="text-fg-muted">—</span>;
  const percent = usedPercent(total, available);
  const used = total - (available ?? 0);
  return (
    <div style={{ minWidth: compact ? 140 : 240, maxWidth: compact ? 220 : 400 }} className="flex flex-col gap-1">
      <Progress value={percent} label={label ?? t("overview.capacity")} tone={percent >= 90 ? "danger" : "brand"} />
      {/* Its own line under the bar, free to wrap: a table cell that keeps to
          one line would otherwise run it past the column. */}
      <span className="block whitespace-normal text-label text-fg-muted">
        {t("capacity.value", { used: formatBytes(used), total: formatBytes(total), available: formatBytes(available ?? 0) })}
      </span>
    </div>
  );
}
