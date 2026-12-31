import { TableAction } from "@/components/resourceTable/TableAction";
import { Button as PoolButton } from "../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { RadioGroup, RadioItem } from "../components/ui/radio-group";
import { message } from "../ui-kit/feedback";
import { apiErrorText } from "../apiError";
import { useIsAdmin } from "../components/useIsAdmin";
import { formatGPUCapacity } from "../gpuMemory";
import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import {
  api, useEvents, usePolling, type GPUListResponse, type GPUPage as GPUListPage,
  type PhysicalGPU, type DGPU,
} from "../api";
import { usePagedList } from "../pagedList";
import { useAddressFilters } from "../listParams";
import PageHeader from "../components/PageHeader";
import { useTranslation } from "react-i18next";
import PartitionCapability from "../components/PartitionCapability";
import { detailBadgeTone, stateLabel } from "./state";
import { cardHasDetail, physicalCardKey } from "../nodes/cardIdentity";
import GPUHealthTag, { gpuHealthStatus, gpuOwned } from "../components/GPUHealth";
import GPUClockState from "../components/GPUClockState";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "../components/ui/card";
import { Tooltip } from "../components/ui/tooltip";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { HelpTip } from "../ui-kit/HelpTip";
import { Notice } from "../ui-kit/Notice";
import { TabItem, TabPanel, Tabs, TabsList } from "../ui-kit/Tabs";
import { CardSchedulingTag } from "./nodes/CardScheduling";
import ResourceTable, { storedPageSize, type ResourceColumn, type ResourcePagination, type ServerSort } from "../components/resourceTable/ResourceTable";
import DGPUQuotaModal from "./DGPUQuotaModal";
import { DGPUDetail, PhysicalGPUDetail, SliceReadingAbsent } from "./gpus/GPUDetailDrawers";
import { allocationBadgeProps, allocationLabels, fmtGiB, fmtPCIeRates, fmtPower, gpuHeading, optionalPercent, shortID, vendorLabel } from "./gpus/gpuFormat";

const GPU_TABLE_ID = "gpus";
const GPU_FILTER_KEYS = ["node", "model", "vendor", "allocation_state"];



export default function GPUPage() {
  const { t } = useTranslation("gpus");
  const admin = useIsAdmin();
  const [search, setSearch] = useState("");
  // The column filters live in the address, named as the list API's parameters
  // (?allocation_state=unusable), so a link such as the overview's count of
  // unusable cards opens the list filtered; a value is passed to the server as
  // written, and one it refuses comes back as the list's error.
  const [filters, setFilters] = useAddressFilters(GPU_FILTER_KEYS);
  const [searchParams, setSearchParams] = useSearchParams();
  const [sort, setSort] = useState<ServerSort | null>(null);
  // The server pages, filters and sorts the fleet's GPUs from its 20-second
  // inventory snapshot; polling faster would only reread the same snapshot.
  const physical = usePagedList(api.gpusPage, {
    filters: { q: search, extra: filters, ...(sort ? { sort: `${sort.order === "desc" ? "-" : ""}${sort.key}` } : {}) },
    pageSize: storedPageSize(GPU_TABLE_ID, 20),
    intervalMs: 30000,
  });
  const dgpu = usePolling(api.dgpus, 30000);
  const [visitedDGPU, setVisitedDGPU] = useState(false);
  const [activeTab, setActiveTab] = useState("physical");
  const [detail, setDetail] = useState<PhysicalGPU | null>(null);
  const [dgpuDetail, setDGPUDetail] = useState<DGPU | null>(null);
  const [quotaDeployment, setQuotaDeployment] = useState<number | null>(null);
  useEvents("node", () => { void physical.refresh(); void dgpu.refresh(); });
  useEvents("instance", () => { void physical.refresh(); void dgpu.refresh(); });
  // A deployment's dGPU limit is what a slice under an older one gets at restart.
  useEvents("deployment", () => { void dgpu.refresh(); });

  // A deep link names a GPU that need not be on the current page.
  const target = searchParams.get("gpu");
  useEffect(() => {
    if (!target) return;
    let alive = true;
    // A node-scoped card key, or a legacy link with only the driver's UUID.
    const sep = target.indexOf("/");
    api.gpusPage({ page: 1, page_size: 200, q: sep >= 0 ? target.slice(0, sep) : target })
      .then((page) => {
        if (!alive) return;
        const matches = page.items.filter((gpu) => cardHasDetail(gpu) && (sep >= 0 ? physicalCardKey(gpu) === target : gpu.uuid === target));
        if (sep < 0 && (matches.length > 1 || page.total > page.items.length)) {
          // An old link can name multiple nodes. Show the choices, never an arbitrary host.
          setActiveTab("physical");
          setDetail(null);
          setSearch(target);
        } else if (matches.length === 1) {
          setActiveTab("physical");
          setDetail(matches[0]);
        }
      })
      .catch(() => {});
    return () => { alive = false; };
  }, [target]);

  const closePhysical = () => {
    setDetail(null);
    if (!searchParams.has("gpu")) return;
    const params = new URLSearchParams(searchParams);
    params.delete("gpu");
    setSearchParams(params, { replace: true });
  };

  return (
    <div className="gpu-page">
      <PageHeader
        title={t("page.title")}
        extra={<span className="text-body text-fg-muted">{t("page.physicalCount", { count: physical.data?.overview.total ?? 0 })}</span>}
      />
      <Tabs variant="underline" value={activeTab} onValueChange={value => {
        if (value === "dgpu") setVisitedDGPU(true);
        setActiveTab(value);
      }}>
        <TabsList activationMode="manual" aria-label={t("page.title")} className="mx-0 mt-0 mb-4">
          <TabItem value="physical" label={t("tab.physical")} />
          <TabItem value="dgpu" label={t("tab.dgpu")} />
        </TabsList>
        <TabPanel value="physical" keepMounted>
          <PhysicalGPUView
            page={physical.data}
            loading={physical.loading}
            error={physical.error}
            pagination={physical.pagination}
            search={search}
            onSearch={setSearch}
            filters={filters}
            onFilters={setFilters}
            sort={sort}
            onSort={setSort}
            onOpen={setDetail}
            onRefresh={physical.refetch}
          />
        </TabPanel>
        <TabPanel value="dgpu" keepMounted={visitedDGPU}>
          {admin && (physical.data?.items.some((gpu) => gpu.vf_pool) || dgpu.data?.items.some((row) => row.physical_function_bdf)) &&
            <PoolButton variant="link" onClick={() => setActiveTab("physical")}>{t("vf.manage")}</PoolButton>}
          <DGPUView
            rows={dgpu.data?.items ?? []}
            loading={dgpu.loading}
            error={dgpu.error}
            onOpen={setDGPUDetail}
            onEditQuota={(row) => setQuotaDeployment(row.deployment_id)}
            onRefresh={dgpu.refetch}
          />
        </TabPanel>
      </Tabs>
      {/* An open detail follows the polled list, so its readings stay current;
          a card off the shown page keeps the copy it was opened with. */}
      <PhysicalGPUDetail gpu={detail && (physical.data?.items.find((row) => physicalCardKey(row) === physicalCardKey(detail)) ?? detail)} onClose={closePhysical} />
      <DGPUDetail gpu={dgpuDetail && (dgpu.data?.items.find((row) => row.instance_uuid === dgpuDetail.instance_uuid) ?? dgpuDetail)} onClose={() => setDGPUDetail(null)} />
      {quotaDeployment != null && (
        <DGPUQuotaModal deploymentID={quotaDeployment} onClose={() => setQuotaDeployment(null)} onChanged={() => dgpu.refetch()} />
      )}
    </div>
  );
}

function PhysicalGPUView({ page, loading, error, pagination, search, onSearch, filters, onFilters, sort, onSort, onOpen, onRefresh }: {
  page: GPUListPage | null;
  loading: boolean;
  error: Error | null;
  pagination: ResourcePagination;
  search: string;
  onSearch: (query: string) => void;
  filters: Record<string, string[]>;
  onFilters: (filters: Record<string, string[]>) => void;
  sort: ServerSort | null;
  onSort: (sort: ServerSort | null) => void;
  onOpen: (gpu: PhysicalGPU) => void;
  onRefresh: () => void;
}) {
  const { t } = useTranslation("gpus");
  const navigate = useNavigate();
  // The filter choices cover the whole fleet, as the server lists them.
  const facets = page?.facets;
  const options = useMemo(() => ({
    nodes: (facets?.nodes ?? []).map((node) => ({ value: node.uuid, text: node.name || node.uuid })),
    models: (facets?.models ?? []).map((value) => ({ value, text: value.replace(/^NVIDIA\s+/i, "") })),
    vendors: (facets?.vendors ?? []).map((value) => ({ value, text: vendorLabel(value, t) })),
  }), [facets, t]);
  const filtered = (key: string) => filters[key] ?? null;

  const columns: ResourceColumn<PhysicalGPU>[] = [
    {
      key: "node", role: "name", title: t("column.nodeGPU"), width: 200,
      serverSort: true, filters: options.nodes, filterSearch: true, filteredValue: filtered("node"),
      render: (_, gpu) => (
        <>
          {cardHasDetail(gpu)
            ? (
              <Button
                variant="link"
                className="font-normal no-underline hover:underline"
                onClick={(event) => { event.stopPropagation(); onOpen(gpu); }}
              >
                {gpu.node_name}
              </Button>
            )
            : <span>{gpu.node_name}</span>}
          <span className="resource-table-sub">{gpuHeading(gpu)}</span>
        </>
      ),
    },
    {
      key: "model", title: t("column.model"), width: 190, serverSort: true,
      filters: options.models, filterSearch: true, filteredValue: filtered("model"),
      render: (_, gpu) => gpu.name.replace(/^NVIDIA\s+/i, ""),
    },
    { key: "vendor", title: t("column.vendor"), width: 100, serverSort: true, filters: options.vendors, filteredValue: filtered("vendor"), render: (_, gpu) => vendorLabel(gpu.vendor, t) },
    {
      // One column for what is being asked of the card, with the reason
      // it takes no work — health, ownership, somebody else's process —
      // beside it. There used to be a second, "work state", saying
      // normal/abnormal/unknown from the same verdict: it could only ever
      // repeat this one.
      // Wide enough for the verdict, its reason and the reason's detail
      // button; at 190 the button was cut to a stray "(" beside the tag.
      key: "allocation_state", title: t("column.allocationState"), width: 230, serverSort: true,
      filters: Object.entries(allocationLabels).map(([value, item]) => ({ value, text: t(item.labelKey) })), filteredValue: filtered("allocation_state"),
      render: (_, gpu) => (
        <div className="inline-flex flex-wrap items-center gap-1">
          <Badge {...allocationBadgeProps[gpu.allocation_state]}>{t(allocationLabels[gpu.allocation_state].labelKey)}</Badge>
          {/* Why it takes no work, beside the verdict: a finding, or a card
              that is not this node's, or one held outside the platform, or
              an operator's or an extension's decision. A card without a
              device number has no detail page, so the row is the only place
              this is said. */}
          {(gpuHealthStatus(gpu) !== "OK" || !!gpu.health_code || !gpuOwned(gpu) || !!gpu.foreign_processes?.length || !!gpu.runtime_refusal) && <GPUHealthTag gpu={gpu} />}
          <CardSchedulingTag gpu={gpu} />
        </div>
      ),
    },
    {
      // What is carved out of the card, once anything is; before that, whether
      // it can be. A card that takes no work says nothing here - its
      // backend may be ready on the node, but nothing can be placed on it,
      // and the reason is in the allocation column.
      key: "partition", title: t("column.partitionCapability"), width: 200, ellipsis: false,
      render: (_, gpu) => gpu.vf_pool
        ? <VFPoolAction key={`${gpu.uuid}/${gpu.vf_pool.count}`} gpu={gpu} onRefresh={onRefresh} />
        : <SliceSummary gpu={gpu} />,
    },
    { key: "occupants", title: t("column.occupants"), width: 100, serverSort: true, render: (_, gpu) => gpu.occupants.length || "-" },
    { key: "utilization", title: t("metric.utilization"), width: 100, serverSort: true, render: (_, gpu) => optionalPercent(gpu.load.utilization_pct) },
    {
      key: "memory", title: t("metric.vram"), width: 170, serverSort: true,
      render: (_, gpu) => gpu.load.memory_used_bytes == null ? "-" : `${fmtGiB(gpu.load.memory_used_bytes)} / ${formatGPUCapacity(gpu, fmtGiB)}`,
    },
    { key: "temperature", title: t("metric.temperature"), width: 90, serverSort: true, render: (_, gpu) => gpu.load.temperature_c == null ? "-" : `${gpu.load.temperature_c.toFixed(0)} °C` },
    {
      key: "clock", title: t("metric.smClock"), help: <HelpTip content={t("metric.smClockHelp")} />,
      width: 190, render: (_, gpu) => <GPUClockState clocks={gpu.load.clocks} />,
    },
    {
      key: "power", title: t("column.powerLimit"), width: 125, serverSort: true,
      render: (_, gpu) => fmtPower(gpu.load.power_watts, gpu.power_limit_watts),
    },
    { key: "fan", title: t("metric.fan"), width: 90, defaultHidden: true, serverSort: true, render: (_, gpu) => optionalPercent(gpu.load.fan_speed_pct) },
    {
      key: "pcie", title: "PCIe RX / TX", width: 160, defaultHidden: true,
      render: (_, gpu) => fmtPCIeRates(gpu.load) ?? t("metric.notReported"),
    },
    { key: "bdf", title: "BDF", width: 135, defaultHidden: true, serverSort: true, render: (_, gpu) => gpu.pcie_bdf || t("metric.notReported") },
    { key: "numa", title: "NUMA", width: 80, defaultHidden: true, serverSort: true, render: (_, gpu) => gpu.numa_node < 0 ? "-" : gpu.numa_node },
    {
      key: "actions", role: "actions", width: 100,
      render: (_, gpu) => {
        const hasDetail = cardHasDetail(gpu);
        return (
          <span className="inline-flex items-center gap-0.5" onClick={(event) => event.stopPropagation()}>
            <TableAction icon="manifest" label={t("action.details")} disabled={!hasDetail} hint={hasDetail ? undefined : t("action.noIdentifier")} onClick={() => onOpen(gpu)} />
            <TableAction icon="nodes" label={t("action.openNode")} onClick={() => navigate("/nodes", { state: { nodeUUID: gpu.node_uuid } })} />
          </span>
        );
      },
    },
  ];

  return (
    <>
      <GPUOverviewCards overview={page?.overview} />
      <ResourceTable<PhysicalGPU>
        tableId={GPU_TABLE_ID}
        rowKey={physicalCardKey}
        columns={columns}
        data={page?.items ?? []}
        loading={loading}
        error={error}
        onRefresh={onRefresh}
        pagination={pagination}
        sort={sort}
        onSortChange={onSort}
        onFiltersChange={onFilters}
        search={{ label: t("filter.searchPlaceholder"), value: search, onChange: onSearch, emptyDescription: t("empty.physicalFiltered") }}
        emptyDescription={t("empty.physical")}
        onRow={(gpu) => cardHasDetail(gpu) ? { onClick: () => onOpen(gpu), className: "gpu-clickable-row" } : {}}
      />
    </>
  );
}

function GPUOverviewCards({ overview }: { overview?: GPUListResponse["overview"] }) {
  const { t } = useTranslation("gpus");
  const health = overview?.health ?? { ok: 0, warning: 0, error: 0 };
  const allocation = overview?.allocation ?? { allocated: 0, allocatable: 0, unusable: 0, unknown: 0 };
  const total = overview?.total ?? 0;
  return (
    <div className="gpu-overview-grid">
      <Card className="border border-border-subtle">
        <CardHeader className="border-b border-border-subtle pb-3">
          <CardTitle>
            <span className="inline-flex items-center gap-2">
              <ConsoleIcon.dashboard size={16} aria-hidden="true" />
              {t("overview.health")}
            </span>
          </CardTitle>
        </CardHeader>
        <CardContent className="grid min-h-[150px] grid-cols-[104px_minmax(0,1fr)] items-center gap-3 pt-4 sm:grid-cols-[124px_minmax(0,1fr)] sm:gap-5 sm:px-5">
          <OverviewDonut total={total} value={health.ok} color="var(--success-strong)" label={t("health.ok")} />
          <OverviewLegend items={[
            { label: t("health.ok"), value: health.ok, color: "var(--success-strong)" },
            { label: t("health.warning"), value: health.warning, color: "var(--warning-strong)" },
            { label: t("health.error"), value: health.error, color: "var(--danger-strong)" },
          ]} />
        </CardContent>
      </Card>
      <Card className="border border-border-subtle">
        <CardHeader className="border-b border-border-subtle pb-3">
          <CardTitle>
            <span className="inline-flex items-center gap-2">
              <ConsoleIcon.storage size={16} aria-hidden="true" />
              {t("overview.allocationState")}
            </span>
          </CardTitle>
        </CardHeader>
        <CardContent className="grid min-h-[150px] grid-cols-[104px_minmax(0,1fr)] items-center gap-3 pt-4 sm:grid-cols-[124px_minmax(0,1fr)] sm:gap-5 sm:px-5">
          <OverviewDonut total={total} value={allocation.allocated} color="var(--chart-1)" label={t("allocation.allocated")} />
          <OverviewLegend items={[
            { label: t("allocation.allocated"), value: allocation.allocated, color: "var(--chart-1)" },
            { label: t("allocation.available"), value: allocation.allocatable, color: "var(--success-strong)" },
            { label: t("allocation.unusable"), value: allocation.unusable, color: "var(--danger-strong)" },
            { label: t("allocation.unknown"), value: allocation.unknown, color: "var(--neutral-status-strong)" },
          ]} />
          <span className="col-span-full text-body text-fg-muted">{t("overview.allocationHint")}</span>
        </CardContent>
      </Card>
    </div>
  );
}

function OverviewDonut({ total, value, color, label }: { total: number; value: number; color: string; label: string }) {
  const percent = total ? Math.min(100, Math.max(0, Math.round((value / total) * 100))) : 0;
  const strokeWidth = 6;
  const radius = (104 - strokeWidth) / 2;
  const circumference = 2 * Math.PI * radius;
  const dashOffset = circumference * (1 - percent / 100);
  return (
    <div className="gpu-overview-donut">
      <div
        className="relative grid size-[104px] place-items-center"
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
      >
        <svg width={104} height={104} viewBox="0 0 104 104" className="-rotate-90" aria-hidden="true">
          <circle cx={52} cy={52} r={radius} fill="none" stroke="var(--emphasis)" strokeWidth={strokeWidth} />
          {percent > 0 && (
            <circle
              cx={52}
              cy={52}
              r={radius}
              fill="none"
              stroke={color}
              strokeWidth={strokeWidth}
              strokeLinecap="butt"
              strokeDasharray={circumference}
              strokeDashoffset={dashOffset}
            />
          )}
        </svg>
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center leading-[1.1] text-fg-default">
          <strong className="text-[24px] font-semibold tabular-nums">{value}</strong>
          <small className="mt-1 text-[11px] font-normal text-fg-subtle">{label}</small>
        </div>
      </div>
    </div>
  );
}

function OverviewLegend({ items }: { items: { label: string; value: number; color: string }[] }) {
  return (
    <div className="gpu-overview-legend">
      {items.map((item) => (
        <div key={item.label}>
          <span style={{ backgroundColor: item.color }} />
          <span className="text-body text-fg-muted">{item.label}</span>
          <strong>{item.value}</strong>
        </div>
      ))}
    </div>
  );
}

function DGPUView({ rows, loading, error, onOpen, onEditQuota, onRefresh }: { rows: DGPU[]; loading: boolean; error: Error | null; onOpen: (gpu: DGPU) => void; onEditQuota: (gpu: DGPU) => void; onRefresh: () => void }) {
  const { t } = useTranslation("gpus");
  const columns: ResourceColumn<DGPU>[] = [
    {
      key: "deployment", role: "name", title: t("column.deployment"), width: 180, sortValue: (row) => row.deployment_name,
      render: (_, row) => (
        <Button
          variant="link"
          className="font-normal no-underline hover:underline"
          onClick={(event) => { event.stopPropagation(); onOpen(row); }}
        >
          {row.deployment_name || t("unnamedDeployment")}
        </Button>
      ),
    },
    { key: "instance", title: t("column.instance"), width: 130, render: (_, row) => <code className="font-mono text-body">{shortID(row.instance_uuid)}</code> },
    { key: "state", title: t("column.state"), width: 110, sortValue: (row) => row.state, render: (_, row) => <SliceState row={row} /> },
    { key: "node", title: t("column.node"), width: 140, sortValue: (row) => row.node_name, render: (_, row) => <Link to="/nodes" state={{ nodeUUID: row.node_uuid }} onClick={(event) => event.stopPropagation()}>{row.node_name}</Link> },
    { key: "gpu", title: t("column.physicalGPU"), width: 170, sortValue: (row) => `${row.node_name}\u0000${String(row.gpu_index).padStart(4, "0")}`, render: (_, row) => `${row.gpu_name?.replace(/^NVIDIA\s+/i, "") || "GPU"} #${row.gpu_index}` },
    {
      key: "memory_limit", title: t("column.vramLimit"), width: 130, sortValue: (row) => row.memory_limit_bytes,
      render: (_, row) => row.pending_limit_bytes
        ? (
          <div className="flex flex-col items-start gap-0.5">
            <span>{fmtGiB(row.memory_limit_bytes)}</span>
            <Tooltip content={t("quota.pendingTooltip")}>
              <Badge color="orange" size="sm" tabIndex={0}>{t("quota.pendingTag", { limit: fmtGiB(row.pending_limit_bytes) })}</Badge>
            </Tooltip>
          </div>
        )
        : fmtGiB(row.memory_limit_bytes),
    },
    {
      key: "memory_used",
      label: t("column.actualVRAM"),
      title: <Tooltip content={t("tooltip.actualVRAM")}><span className="gpu-column-help">{t("column.actualVRAM")}</span></Tooltip>,
      width: 120,
      sortValue: (row) => row.memory_used_bytes,
      render: (_, row) => row.memory_used_bytes == null ? <SliceReadingAbsent unsupported={row.memory_used_unsupported} /> : fmtGiB(row.memory_used_bytes),
    },
    { key: "sm_limit", title: t("column.smLimit"), width: 110, sortValue: (row) => row.sm_limit_pct, render: (_, row) => row.sm_limit_pct ? `${row.sm_limit_pct}%` : "-" },
    {
      key: "sm_util",
      label: t("column.smReference"),
      title: <Tooltip content={t("tooltip.smReference")}><span className="gpu-column-help">{t("column.smReference")}</span></Tooltip>,
      width: 110,
      sortValue: (row) => row.sm_util_pct,
      render: (_, row) => row.sm_util_pct == null ? <SliceReadingAbsent unsupported={row.sm_util_unsupported} /> : `${row.sm_util_pct.toFixed(0)}%`,
    },
    {
      key: "actions", role: "actions", width: 120,
      render: (_, row) => (
        <span className="inline-flex items-center gap-0.5" onClick={(event) => event.stopPropagation()}>
          <TableAction icon="manifest" label={t("action.details")} onClick={() => onOpen(row)} />
          {!row.physical_function_bdf && <TableAction icon="edit" label={t("action.editQuota")} onClick={() => onEditQuota(row)} />}
          <Tooltip content={t("action.openDeployment")}>
            <Button asChild variant="ghost" size="sm" iconOnly>
              <Link to={`/deployments?deployment=${row.deployment_id}`} aria-label={t("action.openDeployment")}>
                <ConsoleIcon.deployments size={16} />
              </Link>
            </Button>
          </Tooltip>
        </span>
      ),
    },
  ];
  return (
    <>
      <Notice className="dgpu-note" tone="info" title={t("dgpu.note")} />
      <ResourceTable<DGPU>
        tableId="dgpus"
        rowKey={(row) => `${row.instance_uuid}:${row.gpu_index}`}
        columns={columns}
        data={rows}
        loading={loading}
        error={error}
        onRefresh={onRefresh}
        search={{ label: t("filter.searchDGPU"), emptyDescription: t("empty.dgpuFiltered"),
          text: (row) => [row.deployment_name, row.instance_uuid, row.node_name, row.gpu_name] }}
        emptyDescription={t("empty.dgpu")}
        onRow={(row) => ({ onClick: () => onOpen(row), className: "gpu-clickable-row" })}
      />
    </>
  );
}

// SliceSummary is the dGPU column of the card list.
function SliceSummary({ gpu }: { gpu: PhysicalGPU }) {
  const { t } = useTranslation("gpus");
  if (gpu.physical_function_bdf) return <span>SR-IOV · {formatGPUCapacity(gpu, fmtGiB)}<br />PF {gpu.physical_function_bdf}</span>;
  const slices = gpu.occupants.filter((item) => (item.limit_bytes ?? 0) > 0);
  if (slices.length) {
    const limit = slices.reduce((sum, item) => sum + (item.limit_bytes ?? 0), 0);
    return (
      <Tooltip content={t("slices.summaryTitle", { limit: fmtGiB(limit), total: formatGPUCapacity(gpu, fmtGiB) })}>
        <Badge status="info" tabIndex={0}>
          {t("slices.summary", { count: slices.length, limit: fmtGiB(limit), total: formatGPUCapacity(gpu, fmtGiB) })}
        </Badge>
      </Tooltip>
    );
  }
  if (!gpu.schedulable || !gpu.partition_capabilities?.length) return <>-</>;
  return (
    <div className="flex flex-col gap-0.5">
      {gpu.partition_capabilities.map((capability) => <PartitionCapability key={capability.backend} capability={capability} compact />)}
    </div>
  );
}

// SliceState is a slice's lifecycle, with a sleeper named as one: the ledger
// keeps only its residue, and "running" alone would read as holding its quota.
function SliceState({ row }: { row: DGPU }) {
  const { t } = useTranslation("gpus");
  const { t: tc } = useTranslation("common");
  if (row.sleep_level) return <Badge variant="plain" size="lg" status="neutral">{t("state.asleep", { level: row.sleep_level })}</Badge>;
  const label = stateLabel(row.state, tc);
  return <Badge variant="plain" size="lg" status={detailBadgeTone[label.status]}>{label.text}</Badge>;
}

// The parent owns the layout. A child can be released by its deployment,
// never removed independently of its siblings.
export function VFPoolAction({ gpu, onRefresh }: { gpu: PhysicalGPU; onRefresh: () => void }) {
  const { t } = useTranslation("gpus");
  const { t: common } = useTranslation("common");
  const admin = useIsAdmin();
  const [target, setTarget] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const [waiting, setWaiting] = useState(false);
  const pool = gpu.vf_pool;
  useEffect(() => {
    setWaiting(false);
  }, [pool?.count]);
  if (!pool?.counts?.length || !gpu.pcie_bdf) return null;
  const restore = pool.count > 0;
  const action = t(restore ? "vf.restore" : "vf.split");
  const busy = !!pool.busy?.length;
  const totalGiB = gpu.memory_total_bytes / (1024 ** 3);
  const layout = (n: number) => n ? t("vf.layout", { parts: n, gib: totalGiB / n }) : t("vf.whole", { gib: totalGiB });

  async function apply() {
    if (!admin || !pool || !gpu.pcie_bdf || target === null || busy || saving || waiting) return;
    setSaving(true);
    try {
      await api.changeVFPool(gpu.node_uuid, {
        uuid: gpu.uuid, pcie_bdf: gpu.pcie_bdf, from_count: pool.count, count: target,
      });
      setWaiting(true);
      message.success(t("vf.done"));
    } catch (error) {
      message.error(apiErrorText(common, error));
    } finally {
      setSaving(false);
      setTarget(null);
      onRefresh();
    }
  }

  return <div onClick={(event) => event.stopPropagation()}>
    <div>{layout(pool.count)}</div>
    {admin && <>
      <PoolButton size="sm" variant="secondary" disabled={busy || waiting} onClick={() => setTarget(restore ? 0 : pool.counts[0])}>
        {waiting ? t("vf.waiting") : action}
      </PoolButton>
      {busy && <div className="text-fg-muted">{t("vf.busy", { cards: pool.busy?.join(", ") })}</div>}
      <Dialog open={target !== null} onOpenChange={(open) => { if (!open && !saving) setTarget(null); }}>
        {target !== null && <DialogContent nestedBackdrop closeButtonLabel={common("actions.close")} closeButtonDisabled={saving} className="flex flex-col gap-4">
          <DialogHeader>
            <DialogTitle className="inline-flex items-center gap-1.5">
              {action}
              <HelpTip content={restore ? t("vf.restoreHelp", { gib: totalGiB }) : t("vf.splitHelp")} />
            </DialogTitle>
          </DialogHeader>
          <strong>{gpu.node_name} · GPU {gpu.index} · PF {gpu.pcie_bdf}</strong>
          {restore ? <div>{layout(pool.count)} → {layout(0)}</div> :
            <RadioGroup aria-label={action} value={String(target)} disabled={saving}
              onValueChange={(value) => setTarget(pool.counts.find((n) => String(n) === value) ?? null)}>
              {pool.counts.map((n, index) => <RadioItem key={n} index={index} value={String(n)} label={layout(n)} />)}
            </RadioGroup>}
          <Notice tone="warning" title={busy ? t("vf.busy", { cards: pool.busy?.join(", ") }) : t("vf.exclusive")} />
          <DialogFooter>
            <PoolButton variant="secondary" disabled={saving} onClick={() => setTarget(null)}>{common("actions.cancel")}</PoolButton>
            <PoolButton variant={restore ? "destructive" : "primary"} loading={saving} disabled={busy || saving} onClick={() => void apply()}>{action}</PoolButton>
          </DialogFooter>
        </DialogContent>}
      </Dialog>
    </>}
  </div>;
}
