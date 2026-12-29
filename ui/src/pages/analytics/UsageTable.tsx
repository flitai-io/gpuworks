import { useTranslation } from "react-i18next";
import type { Granularity, UsageCounts } from "../../analyticsApi";
import { DASH, fmtInt } from "./format";
import { DeploymentCell, KeyCell, NameCell, deploymentTitle, keyTitle } from "./names";
import RateBar from "./RateBar";
import StatsTable, { type StatsColumn } from "./StatsTable";
import { hitRate, uncachedTokens, type UsageGroupBy, type UsageNode } from "./usageModel";
import { shortTime } from "./zoned";

function nodeName(t: ReturnType<typeof useTranslation>["t"], n: UsageNode): string {
  if (n.key) return keyTitle(t, n.key).title;
  if (n.deployment) return deploymentTitle(t, n.deployment);
  return n.model ?? "";
}

function dayLabel(ms: number, tz: string): string {
  return shortTime(ms, tz).slice(0, 5);
}

// UsageTable is the token usage detail: the rows grouped by key, deployment
// or model, each expanding into the next level down, with a totals row.
export default function UsageTable({ tree, totals, group, granularity, tz }: {
  tree: UsageNode[];
  totals: UsageCounts;
  group: UsageGroupBy;
  granularity: Granularity;
  tz: string;
}) {
  const { t } = useTranslation("analytics");
  const span = (n: { firstMs: number; lastMs: number }) => {
    if (!n.lastMs) return DASH;
    const fmt = granularity === "day" ? dayLabel : shortTime;
    return `${fmt(n.firstMs, tz)} → ${fmt(n.lastMs, tz)}`;
  };
  const scope = (n: UsageNode) => {
    if (n.level === "child") return <span className="text-fg-muted">{DASH}</span>;
    if (n.kind === "key") {
      const names = (n.deployments ?? []).map((d) => deploymentTitle(t, d));
      return names.length > 2 ? `${names.slice(0, 2).join(", ")} ${t("usage.table.more", { count: names.length - 2 })}` : names.join(", ");
    }
    if (n.kind === "deployment") return t("usage.table.keys", { count: n.keyCount ?? 0 });
    return t("usage.table.deploymentsOfModel", { count: n.deployments?.length ?? 0, keys: n.keyCount ?? 0 });
  };
  const num = (get: (n: UsageNode) => number | null) => ({
    compare: (a: UsageNode, b: UsageNode) => (get(a) ?? -1) - (get(b) ?? -1),
    render: (n: UsageNode) => fmtInt(get(n)),
  });
  const columns: StatsColumn<UsageNode>[] = [
    {
      key: "name",
      title: t(`usage.table.group.${group}`),
      width: 260,
      compare: (a, b) => nodeName(t, a).localeCompare(nodeName(t, b)),
      render: (n) => {
        if (n.key) return <KeyCell t={t} info={n.key} />;
        if (n.deployment) return <DeploymentCell t={t} deployment={n.deployment} />;
        return <NameCell title={n.model} />;
      },
    },
    { key: "scope", title: t("usage.table.scope"), width: 200, render: (n) => scope(n) },
    { key: "requests", title: t("usage.table.requests"), ...num((n) => n.counts.requests) },
    { key: "input", title: t("usage.table.input"), ...num((n) => n.counts.prompt_tokens) },
    { key: "cached", title: t("usage.table.cached"), ...num((n) => n.counts.cached_tokens) },
    {
      key: "rate",
      title: t("usage.table.hitRate"),
      compare: (a, b) => (hitRate(a.counts) ?? -1) - (hitRate(b.counts) ?? -1),
      render: (n) => <RateBar percent={hitRate(n.counts)} />,
    },
    { key: "uncached", title: t("usage.table.uncached"), ...num((n) => uncachedTokens(n.counts)) },
    { key: "output", title: t("usage.table.output"), ...num((n) => n.counts.completion_tokens) },
    { key: "noUsage", title: t("usage.table.noUsage"), ...num((n) => n.counts.no_usage) },
    { key: "span", title: t("usage.table.span"), width: 190, render: (n) => <span className="whitespace-nowrap">{span(n)}</span> },
  ];
  return (
    <StatsTable<UsageNode>
      label={t("usage.table.title")}
      columns={columns}
      rows={tree}
      rowKey={(n) => n.id}
      childrenOf={(n) => n.children}
      sortBy="input"
      minWidth={1280}
      totals={[
        t("table.total"), DASH, fmtInt(totals.requests), fmtInt(totals.prompt_tokens), fmtInt(totals.cached_tokens), <RateBar percent={hitRate(totals)} />,
        fmtInt(uncachedTokens(totals)), fmtInt(totals.completion_tokens), fmtInt(totals.no_usage), DASH,
      ]}
    />
  );
}
