import { useTranslation } from "react-i18next";
import type { GpuGroupBy } from "../../analyticsApi";
import { Badge } from "../../components/ui/badge";
import { formatBytes } from "../../format";
import { colors } from "../../theme/tokens";
import { DASH, fmtCelsius, fmtPct, fmtWatts } from "./format";
import { NameCell } from "./names";
import { isIdle, type GpuRow } from "./gpuModel";
import StatsTable, { type StatsColumn } from "./StatsTable";

const cmp = (a: number | null, b: number | null) => (a ?? -1) - (b ?? -1);

// GpuTable lists the cards (or their groups) with the range's figures; rows
// whose utilization stayed under the idle line are tinted and tagged.
export default function GpuTable({ rows, group }: { rows: GpuRow[]; group: GpuGroupBy }) {
  const { t } = useTranslation("analytics");
  const mem = (bytes: number | null, percent: number | null) =>
    bytes == null ? DASH : (
      <div>
        {formatBytes(bytes)}
        <div><span className="text-label text-fg-muted">{fmtPct(percent)}</span></div>
      </div>
    );
  const columns: StatsColumn<GpuRow>[] = [
    {
      key: "unit",
      title: t(`gpus.table.unit.${group}`),
      width: 240,
      compare: (a, b) => a.title.localeCompare(b.title),
      render: (r) => (
        <NameCell
          title={r.title}
          sub={r.sub}
          tags={<>
            {isIdle(r.utilAvg) && <Badge size="sm">{t("gpus.table.idle")}</Badge>}
            {r.nodeDeleted && <Badge size="sm" status="warning">{t("gpus.table.nodeDeleted")}</Badge>}
            {r.removed > 0 && !r.nodeDeleted && <Badge size="sm">{group === "gpu" ? t("gpus.table.removed") : t("gpus.table.removedCount", { count: r.removed })}</Badge>}
          </>}
        />
      ),
    },
    { key: "util", title: t("gpus.table.utilAvg"), compare: (a, b) => cmp(a.utilAvg, b.utilAvg), render: (r) => fmtPct(r.utilAvg) },
    { key: "utilMax", title: t("gpus.table.utilMax"), compare: (a, b) => cmp(a.utilMax, b.utilMax), render: (r) => fmtPct(r.utilMax) },
    { key: "mem", title: t("gpus.table.memAvg"), compare: (a, b) => cmp(a.memAvg, b.memAvg), render: (r) => mem(r.memAvg, r.memAvgPercent) },
    { key: "memMax", title: t("gpus.table.memMax"), compare: (a, b) => cmp(a.memMax, b.memMax), render: (r) => mem(r.memMax, r.memMaxPercent) },
    { key: "power", title: group === "gpu" ? t("gpus.table.power") : t("gpus.table.powerPerCard"), compare: (a, b) => cmp(a.powerAvg, b.powerAvg), render: (r) => fmtWatts(r.powerAvg) },
    { key: "temp", title: t("gpus.table.tempMax"), compare: (a, b) => cmp(a.tempMax, b.tempMax), render: (r) => fmtCelsius(r.tempMax) },
    {
      key: "deployments",
      title: t("gpus.table.deployments"),
      width: 220,
      render: (r) => (
        <div>
          {r.deployments.map((d) => (
            <div key={d.name}>{d.name}{r.cardCount > 1 && <span className="text-label text-fg-muted"> × {d.cards}</span>}</div>
          ))}
          {r.computeContainers > 0 && <div>{t("names.computeContainers")}{r.cardCount > 1 && <span className="text-label text-fg-muted"> × {r.computeContainers}</span>}</div>}
          {r.unassigned > 0 && <div><span className="text-fg-muted">{t("gpus.table.unassigned")}{r.cardCount > 1 ? ` × ${r.unassigned}` : ""}</span></div>}
        </div>
      ),
    },
  ];
  return (
    <StatsTable<GpuRow>
      label={t(`gpus.table.title.${group}`)}
      columns={columns}
      rows={rows}
      rowKey={(r) => r.id}
      sortBy="util"
      minWidth={1100}
      rowStyle={(r) => (isIdle(r.utilAvg) ? { background: colors.canvas } : undefined)}
    />
  );
}
