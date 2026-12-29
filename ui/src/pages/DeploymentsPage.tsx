import { eligibilityRefusal } from "../deploymentCapabilities";
import { TableAction, TableMenuItem } from "@/components/resourceTable/TableAction";
import ClippedText from "../ui-kit/ClippedText";
import { playgroundRoute } from "./playground/route";
import { useEffect, useMemo, useRef, useState } from "react";
import { message } from "../ui-kit/feedback";
import { Tooltip } from "../components/ui/tooltip";
import { Button } from "../components/ui/button";
import { Badge } from "./DeploymentControls";
import { Card } from "../components/ui/card";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../components/ui/dropdown";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { api, useEventPayload, useEvents, usePolling, type ChangeEvent, type Deployment, type DeploymentListItem, type DeploymentRuntimeNode, type Instance } from "../api";
import { ListPreparationAction, PreparationLabel } from "./DeploymentPreparation";
import { effectiveDeploymentState, partlyAsleep, stateLabel } from "./state";
import DeploymentCatalogTemplateModal from "./DeploymentCatalogTemplateModal";
import DeploymentDetail, { DeleteDeploymentDialog } from "./DeploymentDetailDrawer";
import type { DeploymentActions } from "./DeploymentLifecycleActions";
import ResourceTable, { storedPageSize, type ResourceColumn, type ServerSort } from "../components/resourceTable/ResourceTable";
import { formatTime } from "../i18n/datetime";
import { usePagedList } from "../pagedList";
import { useAddressFilters, withListParams } from "../listParams";
import PageHeader from "../components/PageHeader";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { createRefreshCoalescer } from "./evaluations/evaluationRefresh";
import { localizedText } from "../i18n/localizedText";
import { apiErrorText } from "../apiError";
import CopyButton, { useCopy } from "../components/CopyButton";
import { useCopyDeploymentExample } from "./useCopyDeploymentExample";
import { migrateDeploymentColumnPrefs } from "./deploymentColumnPrefs";
import { HealthCheckHelp, HealthTag } from "../components/DeploymentHealth";
import DeploymentBatchActions, { type DeploymentBatchTarget } from "./DeploymentBatchActions";

export { actualNodesDiffer, DeploymentRuntimeNodeLinks } from "./DeploymentDetailOverview";

const DEPLOYMENT_PAGE_SIZE = 20;
const DEPLOYMENT_TABLE_ID = "deployments";
const DEPLOYMENT_LIST_STATES = ["running", "partial", "sleeping", "asleep", "offline", "starting", "pulling", "pending", "failed", "stopped", "deleting"];

export function deploymentTerminalInstances(deployment: Deployment): Instance[] {
  return (deployment.instances || []).filter((instance) => ["starting", "optimizing", "running"].includes(instance.state) && Boolean(instance.node_uuid && instance.container_id));
}

export function containerTerminalURL(instance: Instance): string {
  return `/nodes/${encodeURIComponent(instance.node_uuid)}/terminal?target=container&ref=${encodeURIComponent(instance.container_id || "")}`;
}

// The list carries ready/desired totals for ordinary and PD deployments.
// Missing readiness stays unknown rather than looking like a ready count.
function replicaCount(d: DeploymentListItem): string {
  const desired = d.replicas ?? 0;
  return `${d.ready_replicas ?? "—"}/${desired}`;
}

// asleepActionHint is the tooltip on an action the deployment cannot take yet.
// A sleep order explains itself: the runtime is fine, and requests are refused
// until someone wakes the deployment, which is not what "not running yet" says.
function asleepActionHint(d: DeploymentListItem, t: (key: string) => string): string {
  switch (effectiveDeploymentState(d)) {
    case "asleep":
    case "sleeping":
      return t("page.asleepUnavailable");
    case "running":
      return "";
    default:
      return t("page.runtimeUnavailable");
  }
}

export default function DeploymentsPage() {
  const { t, i18n } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const [copy, copyHolder] = useCopy();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  // The server pages, searches and filters: at thousands of deployments the
  // page used to fetch and render every one of them every few seconds.
  const [initialPageSize] = useState(() => {
    migrateDeploymentColumnPrefs();
    return storedPageSize(DEPLOYMENT_TABLE_ID, DEPLOYMENT_PAGE_SIZE);
  });
  const [search, setSearch] = useState("");
  const [{ state: states = [], node: nodes = [] }, setFilters] = useAddressFilters(["state", "node"]);
  const [sort, setSort] = useState<ServerSort | null>(null);
  const { data, refetch, refresh, loading, error, updatedAt, pagination } = usePagedList(api.deploymentsPage, {
    filters: { q: search, state: states, ...(nodes.length ? { extra: { node: nodes } } : {}), ...(sort ? { sort: `${sort.order === "desc" ? "-" : ""}${sort.key}` } : {}) },
    pageSize: initialPageSize,
    intervalMs: 8000,
  });
  const filtered = search.trim() !== "" || states.length > 0 || nodes.length > 0;
  // The batch scope is this page's checked rows; another page, order or
  // filter starts it again.
  const [selected, setSelected] = useState<DeploymentBatchTarget[]>([]);
  const stateFilter = states.join(","), nodeFilter = nodes.join(",");
  useEffect(() => setSelected([]), [search, stateFilter, nodeFilter, sort, pagination.current, pagination.pageSize]);
  const routingPolicies = usePolling(api.routingPolicies, 0);
  const requested = Number(searchParams.get("deployment"));
  const detailId = Number.isInteger(requested) && requested > 0 ? requested : null;
  const routingOptions = useMemo(
    () => (routingPolicies.data?.items ?? []).map((policy) => ({ value: policy.value, label: localizedText(policy.label, i18n.language) })),
    [routingPolicies.data, i18n.language],
  );
  // Image pulls report progress frequently. SSE updates refresh the existing
  // rows at most once per second so an event stream cannot keep the initial
  // request in a perpetual trailing-refresh loop.
  const refreshRef = useRef(refresh);
  refreshRef.current = refresh;
  const eventRefresh = useMemo(() => createRefreshCoalescer(() => refreshRef.current(), 1000), []);
  useEffect(() => () => eventRefresh.dispose(), [eventRefresh]);
  // No column of the list shows byte counters, and with a fleet downloading
  // there is always a progress notice in flight: reloading every deployment for
  // each would never stop. The open drawer below still follows progress, for the
  // one deployment it shows.
  const refreshUnlessProgress = (event: ChangeEvent) => { if (event.reason !== "progress") eventRefresh.trigger(); };
  useEvents("deployment", eventRefresh.trigger);
  useEventPayload("instance", refreshUnlessProgress);
  useEventPayload("modelfile", refreshUnlessProgress);
  useEventPayload("node", (event) => { if (event.reason?.startsWith("state:")) eventRefresh.trigger(); });
  const openDetail = (id: number) => setSearchParams(withListParams(searchParams, ["deployment", "instance"], { deployment: [String(id)] }));
  const closeDetail = () => setSearchParams(withListParams(searchParams, ["deployment", "instance"], {}));
  const clone = async (dep: DeploymentListItem) => { try { await api.cloneDeployment(dep.id); message.success(t("page.cloneCreated")); refetch(); } catch (e) { message.error(t("page.cloneFailed", { detail: apiErrorText(tCommon, e) })); } };
  const benchmark = (dep: DeploymentListItem) => navigate(`/evaluations?create=saturation&deployment_id=${dep.id}`);
  const openTerminal = async (deployment: DeploymentListItem) => {
    const tab = window.open("about:blank", "_blank");
    if (tab) tab.opener = null;
    try {
      const detail = await api.deployment(deployment.id);
      const instance = deploymentTerminalInstances(detail)[0];
      if (!instance) throw new Error(t("instanceTerminal.unavailable"));
      const target = containerTerminalURL(instance);
      if (tab) tab.location.replace(target);
      else window.location.assign(target);
    } catch (error) {
      tab?.close();
      message.error(t("instanceTerminal.openFailed", { detail: (error as Error).message }));
    }
  };
  const [deleting, setDeleting] = useState<DeploymentListItem | null>(null);
  const [templating, setTemplating] = useState<number | null>(null);
  const [copyingCurl, copyCurl] = useCopyDeploymentExample(copy);

  function deploymentDeleted(id: number) {
    if (id === detailId) closeDetail();
    refetch();
  }

  function actionsFor(d: DeploymentListItem): DeploymentActions {
    const state = effectiveDeploymentState(d);
    const running = state === "running";
    const unavailable = asleepActionHint(d, t);
    const playground = t("page.openPlayground");
    const curl = t("page.copyCurl");
    const cloneRefusal = eligibilityRefusal(tCommon, d.clone_eligible);
    return {
      primary: [
        { key: "playground", label: playground, icon: <ConsoleIcon.playground size={16} aria-hidden />,
          hint: running ? [playground, (d.operations ?? []).map(op => op.type).join(", ")].filter(Boolean).join(" · ") : unavailable,
          disabled: !running || !d.operations?.length, onClick: () => {
            const op = d.operations?.[0];
            if (op) navigate(playgroundRoute(op, d.served_name || d.model_name));
          } },
        // The command is the server's, built from the operation the model
        // declares first; a model that declares none has nothing to copy.
        { key: "curl", label: curl, icon: <ConsoleIcon.copy size={16} aria-hidden />, hint: running ? curl : unavailable,
          disabled: !running || !d.operations?.length, loading: copyingCurl === d.id, onClick: () => void copyCurl(d) },
      ],
      terminal: { key: "terminal", label: t("instanceTerminal.open"), icon: <ConsoleIcon.terminal size={16} aria-hidden />,
        disabled: !["starting", "optimizing", "running", "partial", "sleeping", "asleep"].includes(state), onClick: () => void openTerminal(d) },
      menu: [
        { key: "edit", label: t("page.edit"), icon: <ConsoleIcon.edit size={16} aria-hidden />, disabled: d.desired_state === "deleting", onClick: () => navigate(`/deploy?edit=${d.id}`) },
        { key: "clone", label: t("page.clone"), icon: <ConsoleIcon.copy size={16} aria-hidden />, hint: cloneRefusal, disabled: !!cloneRefusal, onClick: () => void clone(d) },
        { key: "cloneModify", label: t("page.cloneModify"), icon: <ConsoleIcon.copy size={16} aria-hidden />, hint: cloneRefusal, disabled: !!cloneRefusal, onClick: () => navigate(`/deploy?from=${d.id}`) },
        { key: "benchmark", label: t("page.benchmark"), icon: <ConsoleIcon.evaluations size={16} aria-hidden />, disabled: !running, onClick: () => void benchmark(d) },
        { key: "catalogTemplate", label: t("catalogTemplate.open"), icon: <ConsoleIcon.inferenceTemplates size={16} aria-hidden />, disabled: !running, onClick: () => setTemplating(d.id) },
      ],
    };
  }

  const columns: ResourceColumn<DeploymentListItem>[] = [
    {
      key: "name",
      role: "name",
      title: t("page.column.name"),
      width: 220,
      serverSort: true,
      render: (_: unknown, d: DeploymentListItem) => <Button variant="link" onClick={() => openDetail(d.id)}>{d.name}</Button>,
    },
    {
      key: "state",
      title: t("page.column.state"),
      width: 120,
      serverSort: true,
      filters: DEPLOYMENT_LIST_STATES.map((state) => ({ value: state, text: stateLabel(state, tCommon).text })),
      filteredValue: states,
      render: (_: unknown, deployment: DeploymentListItem) => {
        const state = effectiveDeploymentState(deployment);
        const b = stateLabel(state, tCommon);
        // A partly slept deployment still serves, so it keeps the running
        // text; the count beside it says how much of it is awake, which a
        // plain green badge would hide.
        const partial = partlyAsleep(deployment);
        // A failed model preparation is the reason the row is not running, so
        // the retry is offered here, where that state is read - not only in
        // the drawer behind it (GWKS-143).
        return <>
          <Badge status={partial ? "processing" : b.status} text={b.text} />
          {partial && <span className="text-fg-muted resource-table-sub">{t("sleep.partial", { asleep: deployment.asleep_replicas, total: deployment.replicas ?? 0 })}</span>}
          {deployment.preparation && <span className="text-fg-muted resource-table-sub"><PreparationLabel item={deployment.preparation} /></span>}
          {deployment.preparation && <ListPreparationAction item={deployment.preparation} onChanged={refetch} />}
        </>;
      },
    },
    {
      key: "model",
      title: t("page.column.model"),
      width: 220,
      serverSort: true,
      render: (_: unknown, d: DeploymentListItem) => <ClippedText value={d.model_name} fallback="—" />,
    },
    {
      key: "runtime",
      title: t("page.column.runtime"),
      width: 220,
      render: (_: unknown, d: DeploymentListItem) => (
        <>
          <ClippedText value={d.engine} fallback="—" />
          <ClippedText value={d.image} fallback={t("page.autoImage")} className="resource-table-sub" />
          {/* The server's mark; the drawer explains it and offers the refresh. */}
          {d.image_sources_outdated && <span className="text-fg-warning resource-table-sub">{t("page.imageSourcesOutdated")}</span>}
        </>
      ),
    },
    {
      key: "node",
      title: t("page.column.node"),
      width: 160,
      filters: (data?.node_options ?? []).map((node) => ({ value: node.uuid, text: node.name || node.uuid })),
      filterSearch: true,
      filteredValue: nodes,
      // Where the replicas run now - not where the deployment was asked to run,
      // which has its own column beside it. A spread deployment folds into
      // "198.51.100.31 and 1 more" with every node in the tooltip and the drawer,
      // so no replica's node is hidden behind another's (GWKS-120).
      render: (_: unknown, d: DeploymentListItem) => <DeploymentRuntimeNodes dep={d} />,
    },
    {
      key: "targetNode",
      title: t("page.column.targetNode"),
      width: 160,
      defaultHidden: true,
      // The node the deployment was asked to run on. It stays available beside
      // the actual one rather than carrying both meanings in one field.
      render: (_: unknown, d: DeploymentListItem) => <DeploymentTargetNodes dep={d} />,
    },
    {
      key: "served_name",
      title: t("page.column.servedName"),
      width: 220,
      // GWKS-145: only the name may truncate. Override the table's default
      // cell clipping so the sibling copy button keeps its space.
      className: "overflow-visible text-clip",
      render: (_: unknown, d: DeploymentListItem) => d.served_name
        ? (
          <span className="served-name-cell">
            <ClippedText className="served-name-text truncate" value={d.served_name} />
            <CopyButton size="xs" className="served-name-copy" label={tCommon("copy.named", { name: t("detail.servedName") })} success={tCommon("copy.copied")} text={d.served_name} />
          </span>
        )
        : "—",
    },
    { key: "health", title: <div className="inline-flex items-center gap-0">{t("page.column.health")}<HealthCheckHelp /></div>, width: 140, render: (_: unknown, d: DeploymentListItem) => <HealthTag health={d.health} /> },
    // A list row carries the replica counts; the detail lists the instances.
    { key: "replicas", title: t("page.column.instances"), width: 160, serverSort: true, render: (_: unknown, d: DeploymentListItem) => replicaCount(d) },
    { key: "created_at", title: t("page.column.createdAt"), width: 180, serverSort: true, render: (_: unknown, d: DeploymentListItem) => formatTime(d.created_at) },
    {
      key: "action",
      role: "actions",
      width: 132,
      render: (_: unknown, d: DeploymentListItem) => {
        const { primary, terminal, menu } = actionsFor(d);
        const remove = { key: "delete", label: t("delete.button"), onClick: () => setDeleting(d) };
        return <div className="inline-flex items-center gap-1">
          {primary.map(action => <TableAction key={action.key} label={action.label}
            icon={action.key === "curl" ? "copy" : "playground"} disabled={action.disabled}
            hint={action.disabled && !d.operations?.length && effectiveDeploymentState(d) === "running" ? t("page.noOperations") : action.hint}
            aria-busy={action.loading} aria-disabled={action.loading || undefined}
            onClick={action.loading ? undefined : action.onClick} />)}
          <DropdownMenu>
            <DropdownTrigger render={<TableAction icon="more" label={t("page.more")} />} />
            <DropdownContent align="end">
              {[terminal, ...menu].map((action, index) => (
                <TableMenuItem key={action.key} index={index} leading={action.icon} label={action.label} disabled={action.disabled}
                  hint={action.hint ?? (action.key === "edit" ? t("batch.skip.deleting") : action.key === "terminal" ? t("instanceTerminal.unavailable") : asleepActionHint(d, t))}
                  onSelect={action.onClick} />
              ))}
              <DropdownSeparator />
              <TableMenuItem index={menu.length + 1} icon={ConsoleIcon.delete} label={remove.label} danger onSelect={remove.onClick} />
            </DropdownContent>
          </DropdownMenu>
        </div>;
      },
    },
  ];

  return (
    <>
      {copyHolder}
      <PageHeader
        title={t("page.title")}
        extra={
          <div className="inline-flex items-center gap-2">
            <span className="text-fg-muted">{t("page.count", { count: data?.total ?? 0 })}</span>
            <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => navigate("/deploy")}>{t("page.create")}</Button>
          </div>
        }
      />
      <Card>
        <ResourceTable<DeploymentListItem>
          tableId={DEPLOYMENT_TABLE_ID}
          rowKey="id"
          columns={columns}
          data={data?.items ?? []}
          loading={loading}
          error={error}
          onRefresh={refetch}
          updatedAt={updatedAt}
          pagination={pagination}
          sort={sort}
          onSortChange={setSort}
          onFiltersChange={setFilters}
          toolbarExtra={<DeploymentBatchActions selected={selected} rows={data?.items ?? []} onClear={() => setSelected([])} onDone={() => { setSelected([]); refetch(); }} />}
          rowSelection={{
            selectedRowKeys: selected.map((d) => d.id),
            onChange: (keys, rows) => setSelected((previous) => {
              const byId = new Map(previous.map((target) => [target.id, target]));
              for (const { id, name, served_name } of rows) byId.set(id, { id, name, served_name });
              return keys.flatMap((key) => byId.get(Number(key)) ?? []);
            }),
            getCheckboxProps: (d) => ({ "aria-label": t("batch.selectDeployment", { name: d.name }) }),
          }}
          search={{ label: t("page.search"), value: search, onChange: setSearch, emptyDescription: t("page.emptyFiltered") }}
          emptyDescription={t(filtered ? "page.emptyFiltered" : "page.empty")}
          emptyKind="deployments"
          emptyAction={filtered ? undefined : <Button variant="primary" onClick={() => navigate("/deploy")}>{t("page.create")}</Button>}
        />
      </Card>
      {deleting && <DeleteDeploymentDialog dep={deleting} onClose={() => setDeleting(null)} onDeleted={deploymentDeleted} />}
      {templating != null && <DeploymentCatalogTemplateModal deploymentID={templating} onClose={() => setTemplating(null)} />}
      <DeploymentDetail
        id={detailId}
        focusInstance={searchParams.get("instance")}
        routingPolicies={routingPolicies.data?.items ?? []}
        routingOptions={routingOptions}
        onClose={closeDetail}
        onDeleted={deploymentDeleted}
        actionsFor={actionsFor}
      />
    </>
  );
}

// runtimeNodesLabel names the nodes a deployment's replicas run on now. One
// node prints its name. Several fold to the first and how many nodes there are
// in all - 「198.51.100.31 等 2 台」, "198.51.100.31 and 1 more" - so the cell stays
// one line and still says the deployment is not on one machine. The full set is
// in the cell's tooltip and in the drawer, so a spread deployment can always be
// expanded; it is never printed as a single node.
//
// nodes comes from runtime_nodes, which the server derives from the instance
// rows. Nothing here falls back to the placement target: naming a machine the
// replicas are not on is exactly the bug (GWKS-120).
export function runtimeNodesLabel(
  nodes: DeploymentRuntimeNode[] | undefined,
  folded: (others: number, total: number) => string,
): string {
  if (!nodes?.length) return "—";
  const name = (node: DeploymentRuntimeNode) => node.node_name || node.node_uuid.slice(0, 8);
  const [first, ...rest] = nodes;
  return rest.length ? `${name(first)} ${folded(rest.length, nodes.length)}` : name(first);
}

// The target nodes a deployment was asked to run on: node_names rank by rank
// for a multi-node one, else its single named node. This is the placement
// target, and the drawer labels it as such rather than sharing 「计算节点」 with
// where the replicas run.
export function deploymentTargetLabel(d: Pick<Deployment, "node_name" | "node_names">, leaderUUID?: string): string {
  if ((d.node_names?.length ?? 0) > 1) return d.node_names!.join(", ");
  if ((d.node_names?.length ?? 0) === 1) return d.node_names![0];
  return d.node_name || (leaderUUID ? leaderUUID.slice(0, 8) : "—");
}

// DeploymentRuntimeNodes is the 「计算节点」 cell: the distinct nodes the
// instances are on now, folded to one line, with every node and its instance
// count in the tooltip and the whole list in the drawer.
//
// One node is printed as a link to its page. Several are printed as the folded
// text "198.51.100.31 等 2 台" ("198.51.100.31 and 1 more") inside the tooltip that
// spells out the rest, because a row of links per node would wrap the cell and
// bury the state beside it; the drawer lists one link per node.
function DeploymentRuntimeNodes({ dep }: { dep: Pick<Deployment, "runtime_nodes"> }) {
  const { t } = useTranslation("deployments");
  const [open, setOpen] = useState(false);
  const nodes = dep.runtime_nodes ?? [];
  if (!nodes.length) {
    // No instance exists, so no node hosts a replica - true for a deployment
    // that was never placed and for one that has stopped. Saying so is truer
    // than printing the node that was asked for.
    return <span className="text-fg-muted">{t("page.runtimeNodes.none")}</span>;
  }
  const name = (node: DeploymentRuntimeNode) => node.node_name || node.node_uuid.slice(0, 8);
  if (nodes.length === 1) {
    return <Link to="/nodes" state={{ nodeUUID: nodes[0].node_uuid }}>{name(nodes[0])}</Link>;
  }
  const folded = runtimeNodesLabel(nodes, (others, total) => t("page.runtimeNodes.others", { count: others, total }));
  // The whole set in one string, so hover and a screen reader both learn every
  // node rather than only the first the cell has room for.
  const all = nodes.map((node) => `${name(node)} (${t("page.runtimeNodes.replicas", { count: node.instances })})`).join(", ");
  return (
    <Tooltip content={all} open={open} onOpenChange={setOpen}>
      <button type="button" className="text-start" aria-label={all} onClick={() => setOpen(true)} onBlur={() => setOpen(false)}>{folded}</button>
    </Tooltip>
  );
}

// DeploymentTargetNodes is the optional 「目标节点」 cell: where the deployment
// was asked to run, which is node_name/node_names and can differ from the node
// its replicas actually run on.
function DeploymentTargetNodes({ dep }: { dep: Pick<Deployment, "node_uuid" | "node_name" | "node_names"> }) {
  return <>{deploymentTargetLabel(dep, dep.node_uuid)}</>;
}
