import { Fragment, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../api";
import { schedulingApi, type SchedulingCategory, type SchedulingHistoryEntry } from "../../schedulingApi";
import EmptyState from "../../components/EmptyState";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import TimeRangePicker from "../../components/TimeRangePicker";
import { formatTime } from "../../i18n/datetime";
import { SCHEDULING_QUICK_RANGES, resolveRange, type QuickRangeKey, type TimeRangeSelection } from "../../timeRange";
import { instanceEventText } from "../instanceEvents";
import { NodeLink } from "./NodeLink";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { Spinner } from "../../ui-kit/Spinner";
import { Veil } from "../analytics/Loading";
import Panel from "../analytics/Panel";
import SearchSelect from "../../ui-kit/SearchSelect";

const HISTORY_POLL_MS = 15_000;
// A page shows PAGE_SIZE entries; one more is asked for to know whether there
// is a next page without counting the history.
const PAGE_SIZE = 20;
const CATEGORY_COLORS: Record<SchedulingCategory, "blue" | "red" | "gray"> = { auto: "blue", failure: "red", manual: "gray" };

interface Filters {
  category: SchedulingCategory | "all";
  deployment: number | null;
  // A quick range slides with now, a custom one is fixed.
  range: TimeRangeSelection;
}

// The history opens on the last day.
const DEFAULT_RANGE_KEY: QuickRangeKey = "1d";
const DEFAULT_RANGE: TimeRangeSelection = { kind: "quick", key: DEFAULT_RANGE_KEY };
const NO_FILTERS: Filters = { category: "all", deployment: null, range: DEFAULT_RANGE };

/**
 * The since/until of a history query: since now minus the span for a quick
 * range (it slides as the page polls, so it has no end), and both ends of a
 * custom range.
 */
export function historyWindow(range: TimeRangeSelection, nowMS: number): { since?: string; until?: string } {
  const window = resolveRange(range, nowMS);
  return {
    since: new Date(window.startMS).toISOString(),
    until: range.kind === "custom" ? new Date(window.endMS).toISOString() : undefined,
  };
}

// HistoryCard is the scheduling history: when, why and what the platform or an
// operator did to where, whether and how many replicas run, newest first. It
// pages with the entry id as cursor, like a deployment's timeline.
export default function HistoryCard() {
  const { t } = useTranslation("scheduling");
  const [filters, setFilters] = useState<Filters>(NO_FILTERS);
  // cursors[n] is the `before` of page n+1; the first page has none.
  const [cursors, setCursors] = useState<number[]>([0]);
  const page = cursors.length;
  const before = cursors[page - 1] || undefined;
  const history = usePolling(
    () => {
      return schedulingApi.history({
        limit: PAGE_SIZE + 1,
        before,
        category: filters.category === "all" ? undefined : [filters.category],
        deployment_id: filters.deployment ?? undefined,
        ...historyWindow(filters.range, Date.now()),
      });
    },
    HISTORY_POLL_MS,
    [before, filters.category, filters.deployment, filters.range],
  );
  const refine = (next: Partial<Filters>) => {
    setFilters((current) => ({ ...current, ...next }));
    setCursors([0]);
  };
  const entries = history.data?.items ?? [];
  const shown = entries.slice(0, PAGE_SIZE);
  const hasNext = entries.length > PAGE_SIZE;
  const filtered = filters.category !== "all" || filters.deployment !== null || !(filters.range.kind === "quick" && filters.range.key === DEFAULT_RANGE_KEY);

  let body;
  if (!history.data && history.error) {
    body = (
      <Notice tone="danger" role="alert" title={t("history.loadFailed")} action={<Button variant="tertiary" size="md" onClick={() => void history.refetch()}>{t("page.retry")}</Button>}>{history.error.message}</Notice>
    );
  } else if (!history.data) {
    body = <div className="scheduling-loading"><Spinner label={t("history.loading")} /></div>;
  } else {
    body = (
      <>
        {history.error && (
          <Notice tone="warning" role="alert" className="mb-3" title={t("history.refreshFailed", { detail: history.error.message })} action={<Button variant="tertiary" size="sm" onClick={() => void history.refetch()}>{t("page.retry")}</Button>} />
        )}
        <Veil loading={history.loading}>
          {shown.length === 0 ? (
            <EmptyState kind="data" compact description={t(filtered ? "history.emptyFiltered" : "history.empty")} />
          ) : (
            <HistoryTable rows={shown} />
          )}
        </Veil>
        {(page > 1 || hasNext) && (
          <nav className="scheduling-pagination" aria-label={t("history.pagination")}>
            <div className="flex items-center justify-end gap-2">
              <span className="text-fg-muted">{t("history.page", { page })}</span>
              <Button variant="tertiary" disabled={page === 1} onClick={() => setCursors((current) => current.slice(0, -1))}>{t("history.newer")}</Button>
              <Button variant="tertiary" disabled={!hasNext} onClick={() => setCursors((current) => [...current, shown[shown.length - 1].id])}>{t("history.older")}</Button>
            </div>
          </nav>
        )}
      </>
    );
  }

  return (
    <Panel className="scheduling-card">
      <div className="scheduling-filters flex flex-wrap items-center gap-2">
        <Segmented
          label={t("history.filters.category")}
          value={filters.category}
          options={(["all", "auto", "failure", "manual"] as const).map((value) => ({ value, label: t(`history.category.${value}`) }))}
          onChange={(value) => refine({ category: value as Filters["category"] })}
        />
        <DeploymentFilter value={filters.deployment} onChange={(deployment) => refine({ deployment })} />
        <TimeRangePicker quickRanges={SCHEDULING_QUICK_RANGES} value={filters.range} onChange={(range) => { if (range) refine({ range }); }} />
      </div>
      {body}
    </Panel>
  );
}

// DeploymentFilter picks one deployment by searching names on the server, so
// a fleet's worth of deployments is never loaded into the page.
function DeploymentFilter({ value, onChange }: { value: number | null; onChange: (id: number | null) => void }) {
  const { t } = useTranslation("scheduling");
  const [options, setOptions] = useState<{ value: string; label: string }[]>([]);
  const [search, setSearch] = useState("");
  const chosen = useRef<{ value: string; label: string } | null>(null);
  useEffect(() => {
    let live = true;
    const timer = setTimeout(() => {
      api.deploymentsPage({ page: 1, page_size: 20, q: search.trim() || undefined })
        .then((page) => { if (live) setOptions(page.items.map((item) => ({ value: String(item.id), label: item.name }))); })
        .catch(() => { if (live) setOptions([]); });
    }, search ? 250 : 0);
    return () => { live = false; clearTimeout(timer); };
  }, [search]);
  // The chosen deployment stays an option while the search moves on, after what the search found.
  const id = value === null ? undefined : String(value);
  const shown = chosen.current && id === chosen.current.value && !options.some((o) => o.value === id) ? [...options, chosen.current] : options;
  return (
    <SearchSelect
      clearable
      className="w-60"
      aria-label={t("history.filters.deployment")}
      placeholder={t("history.filters.deploymentPlaceholder")}
      value={id}
      options={shown}
      onSearch={setSearch}
      onChange={(next) => {
        chosen.current = shown.find((o) => o.value === next) ?? null;
        onChange(next === undefined ? null : Number(next));
      }}
      emptyText={t("history.filters.deploymentNone")}
    />
  );
}

// DeploymentRef names a deployment an entry is about: a link to it, or - when
// it was deleted, or the server could not name it - its name or "#id" with no
// page to open.
function DeploymentRef({ id, name, deleted }: { id: number; name?: string; deleted?: boolean }) {
  const { t } = useTranslation("scheduling");
  const label = name || `#${id}`;
  if (deleted) return <span>{t("history.deleted", { name: label })}</span>;
  if (!name) return <span>{label}</span>;
  return <Link to={`/deployments?deployment=${id}`}>{label}</Link>;
}

// TARGET marks where the details name the deployment the entry acted for:
// the wording is plain text (i18next), so the name is put in as a marker and
// each marker is then rendered as a DeploymentRef.
const TARGET = "\u0000target\u0000";

// DetailsCell words an entry as the deployment's own timeline words it, so
// the two read the same, with the deployment it acted for (a yield's) named
// and linked rather than "#id".
function DetailsCell({ row }: { row: SchedulingHistoryEntry }) {
  const { t: tDeployments } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const event = { id: row.id, kind: row.kind, code: row.code, params: row.params, created_at: row.created_at };
  const target = row.target;
  const text = instanceEventText(tDeployments, tCommon, event, { withActor: false, deploymentLabel: target ? () => TARGET : undefined });
  const details = !target || !text.includes(TARGET)
    ? <span>{text}</span>
    : (
      <span>
        {text.split(TARGET).map((part, index) => (
          <Fragment key={index}>
            {index > 0 && <DeploymentRef id={target.id} name={target.name} deleted={target.deleted} />}
            {part}
          </Fragment>
        ))}
      </span>
    );
  if (!row.logs) return details;
  return <span className="flex flex-wrap items-center gap-2">{details}<FailedAttemptLogs logs={row.logs} /></span>;
}

// FailedAttemptLogs opens the logs page on the failed attempt's output in the
// window the server named: the entry gives the cause in a line, its output
// the rest.
function FailedAttemptLogs({ logs }: { logs: NonNullable<SchedulingHistoryEntry["logs"]> }) {
  const { t } = useTranslation("scheduling");
  return <Link to={`/logs?instance=${encodeURIComponent(logs.instance)}&from=${logs.from}&to=${logs.to}`}>{t("history.viewLogs")}</Link>;
}

// NodesCell names the nodes an entry concerns, each opening its drawer; none
// is a dash.
function NodesCell({ nodes }: { nodes?: SchedulingHistoryEntry["nodes"] }) {
  if (!nodes?.length) return <span>—</span>;
  return (
    <span>
      {nodes.map((node, index) => (
        <Fragment key={`${node.uuid ?? ""}:${node.name}`}>
          {index > 0 && ", "}
          <NodeLink uuid={node.uuid} name={node.name} />
        </Fragment>
      ))}
    </span>
  );
}

// HistoryTable lists the entries; the actor has a column of its own.
function HistoryTable({ rows }: { rows: SchedulingHistoryEntry[] }) {
  const { t } = useTranslation("scheduling");
  const columns: ResourceColumn<SchedulingHistoryEntry>[] = [
    { key: "at", title: t("history.columns.at"), width: 160, render: (_: unknown, row) => formatTime(row.created_at) },
    { key: "deployment", title: t("history.columns.deployment"), width: 180, render: (_: unknown, row) => <DeploymentRef id={row.deployment_id} name={row.deployment} deleted={row.deployment_deleted} /> },
    { key: "node", title: t("history.columns.node"), width: 140, render: (_: unknown, row) => <NodesCell nodes={row.nodes} /> },
    { key: "action", title: t("history.columns.action"), width: 160, render: (_: unknown, row) => t(`history.action.${row.code}`, { defaultValue: row.code }) },
    {
      key: "details",
      title: t("history.columns.details"),
      width: 440,
      ellipsis: false,
      render: (_: unknown, row) => <DetailsCell row={row} />,
    },
    { key: "category", title: t("history.columns.category"), width: 90, render: (_: unknown, row) => <Badge size="sm" color={CATEGORY_COLORS[row.category]}>{t(`history.category.${row.category}`)}</Badge> },
    { key: "actor", title: t("history.columns.actor"), width: 110, render: (_: unknown, row) => row.actor || "—" },
  ];
  return <ResourceTable<SchedulingHistoryEntry> tableId="scheduling-history" columns={columns} data={rows} rowKey={(row) => String(row.id)} embedded pagination={false} emptyDescription={t("history.empty")} />;
}
