import { TableAction } from "@/components/resourceTable/TableAction";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import NetworkLabelsDialog from "./NetworkLabelsDialog";
import NetworkLoadTargets from "./NetworkLoadTargets";
import { Button } from "../../components/ui/button";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { Facts } from "../../ui-kit/Facts";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { message } from "../../ui-kit/feedback";
import NetworkTargetTable from "./NetworkTargetTable";
import type { ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import type { NetworkAttachment, NetworkDetail, NetworkNode } from "../../networkTypes";
import DetailDrawer from "../../components/detail/DetailDrawer";
import DetailSection from "../../components/detail/DetailSection";
import { formatTime } from "../../i18n/datetime";
import AttachNetworkModal from "./AttachNetworkModal";
import NetworkFormModal from "./NetworkFormModal";
import NetworkTestPanel from "./NetworkTestPanel";
import NetworkMonitorPanel from "./NetworkMonitorPanel";
import ManagementNodesTable from "./ManagementNodesTable";
import { Endpoint, acceleratorFabric, RoleTags, TypeTag, WarningMark, isAcceleratorRDMA, railAddressTitle, usesRails, sourceText } from "./networkDisplay";
import { BootstrapCell, RailsCell } from "./RDMAEndpoints";
import { HelpTip } from "../../ui-kit/HelpTip";

const tabKeys = ["overview", "monitor", "test"] as const;

type Props = {
  // The network whose detail is open, if any (the list page's ?network=).
  id: number | null;
  managementRevision?: number;
  tab?: string;
  onTab: (key: string) => void;
  onClose: () => void;
  // Something the list shows changed (renamed, deleted).
  onChanged: () => void;
};

// Longer than the drawer's slide-out, so its content stays until it is gone.
const SLIDE_OUT_MS = 400;

/** One network in a drawer over the list: where it applies and which nodes it resolved to, its test, its traffic. */
export default function NetworkDetailDrawer(props: Props) {
  // Reading lives with a shown drawer only. A closing drawer keeps the last
  // network while it slides out, then unmounts and reads nothing.
  const [shown, setShown] = useState<number | null>(props.id);
  if (props.id != null && props.id !== shown) setShown(props.id);
  useEffect(() => {
    if (props.id != null) return;
    const timer = setTimeout(() => setShown(null), SLIDE_OUT_MS);
    return () => clearTimeout(timer);
  }, [props.id]);
  const id = props.id ?? shown;
  if (id == null) return <DetailDrawer open={false} onClose={props.onClose} title="" />;
  return <OpenNetworkDetail key={id} {...props} id={id} open={props.id != null} />;
}

function OpenNetworkDetail({ id, open, managementRevision, tab: requested, onTab, onClose, onChanged }: Omit<Props, "id"> & { id: number; open: boolean }) {
  const { t } = useTranslation("networks");
  const [detail, setDetail] = useState<NetworkDetail | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [attachOpen, setAttachOpen] = useState(false);
  const [editingAttachment, setEditingAttachment] = useState<NetworkAttachment | null>(null);
  const [formOpen, setFormOpen] = useState(false);
  const tab = tabKeys.find((key) => key === requested) ?? "overview";

  const pendingRead = useRef<Promise<NetworkDetail> | null>(null);
  const refreshPending = useRef(false);
  const load = useCallback(function read() {
    refreshPending.current = false;
    const request = api.network(id);
    pendingRead.current = request;
    const finish = (next: NetworkDetail | null, cause: Error | null) => {
      if (pendingRead.current !== request) return;
      pendingRead.current = null;
      // Events request a follow-up, but must not starve the drawer of results
      // when nodes keep reconnecting. Only a newer request supersedes this one.
      if (next) setDetail(next);
      setError(cause);
      if (refreshPending.current) read();
    };
    request.then(next => finish(next, null), (cause: Error) => finish(null, cause));
  }, [id]);
  useEffect(() => {
    if (!open) return;
    if (pendingRead.current) refreshPending.current = true;
    else load();
    return () => { refreshPending.current = false; };
  }, [load, open, managementRevision]);
  // A running test finishes on the server; poll until its result arrives.
  const testRunning = detail?.latest_test?.status === "running";
  useEffect(() => {
    if (!testRunning) return;
    const timer = setInterval(() => { if (!pendingRead.current) load(); }, 2000);
    return () => clearInterval(timer);
  }, [testRunning, load]);

  const current = detail?.id === id ? detail : null;
  const staleRoles = current?.builtin === true && error !== null;
  const readError = error && (
    <Notice role="alert" tone="danger" title={staleRoles ? t("management.refreshFailed") : error.message}
      action={<Button variant="secondary" size="sm" onClick={load}>{t("detail.retry")}</Button>} />
  );
  if (!current) {
    return (
      <DetailDrawer open={open} onClose={onClose} title={t("detail.title")}>
        {readError ?? <Spinner label={t("detail.title")} />}
      </DetailDrawer>
    );
  }
  const name = current.builtin ? t("management.name") : current.name;
  // A change made in the drawer can change what the list shows (a network's
  // attachments, its resolved nodes): the list reads again with it.
  const applyChange = (next: NetworkDetail) => {
    // A read started before this write may still contain the old attachment and its actions.
    pendingRead.current = null;
    setDetail(next);
    setError(null);
  };
  const updated = (next: NetworkDetail) => { applyChange(next); onChanged(); };
  const testTab = { key: "test", label: t("tabs.test"), children: <NetworkTestPanel network={current} onStarted={load} onChanged={current.builtin ? load : applyChange} /> };
  const monitorTab = { key: "monitor", label: t("tabs.monitor"), children: <NetworkMonitorPanel network={current} /> };

  const remove = async () => {
    try {
      await api.deleteNetwork(current.id);
      message.success(t("message.deleted"));
      onChanged();
      onClose();
    } catch (e) {
      message.error(t("message.failed", { detail: (e as Error).message }));
    }
  };

  return (
    <DetailDrawer
      open={open}
      onClose={onClose}
      title={name}
      subtitle={<span className="inline-flex flex-wrap gap-1">{!staleRoles && <RoleTags roles={current.carried_roles ?? current.roles} />}<TypeTag type={current.type} /></span>}
      banner={staleRoles ? readError : undefined}
      // The management network cannot be edited or deleted; what changes is
      // which roles it carries on each node (its node table).
      extra={
        current.builtin ? undefined : (
          <span className="inline-flex items-center gap-2">
            <TableAction icon="edit" label={t("actions.edit")} onClick={() => setFormOpen(true)} />
            <ConfirmPopover title={t("actions.confirmDelete", { name: current.name })} onConfirm={remove} confirmText={t("actions.delete")} cancelText={t("actions.cancel")} destructive trigger={<Button size="sm" variant="destructive">{t("actions.delete")}</Button>} />
          </span>
        )
      }
      activeTab={tab}
      onTabChange={onTab}
      tabs={[
        {
          key: "overview",
          label: t("tabs.overview"),
          children: current.builtin ? (
            <>
              {/* What the network is, point by point; what its switches do is said beside them (ManagementNodesTable). */}
              <Notice className="mb-4" title={t("management.intro.title")}><ul className="detail-points">{(["source", "fixed", "roles"] as const).map((key) => <li key={key}>{t(`management.intro.${key}`)}</li>)}</ul></Notice>
              <DetailSection title={t("detail.resolved", { count: current.nodes.length })}>
                <ManagementNodesTable nodes={current.nodes} stale={staleRoles} onChanged={() => { load(); onChanged(); }} />
              </DetailSection>
            </>
          ) : (
            <NetworkOverview
              key={current.id}
              detail={current}
              description={current.description}
              onDetail={updated}
              onAttach={(attachment) => { setEditingAttachment(attachment); setAttachOpen(true); }}
            />
          ),
        },
        monitorTab,
        testTab,
      ]}
    >
      {!current.builtin && (
        <>
          <AttachNetworkModal
            open={attachOpen}
            network={current}
            attachment={editingAttachment}
            onClose={() => setAttachOpen(false)}
            onSaved={(d) => { setAttachOpen(false); updated(d); }}
          />
          <NetworkFormModal
            open={formOpen}
            network={current}
            roleOptions={current.role_options}
            typeOptions={current.type_options}
            typeRoles={current.type_roles}
            onClose={() => setFormOpen(false)}
            onSaved={(d) => { setFormOpen(false); updated(d); }}
          />
        </>
      )}
    </DetailDrawer>
  );
}

/** A defined network's overview: how it picks addresses, what it is attached to, and the nodes it resolved to. */
function NetworkOverview({ detail, description, onDetail, onAttach }: {
  detail: NetworkDetail;
  description?: string;
  onDetail: (detail: NetworkDetail) => void;
  onAttach: (attachment: NetworkAttachment | null) => void;
}) {
  const { t } = useTranslation("networks");
  const rails = usesRails(detail.type);
  const cards = isAcceleratorRDMA(detail.type);
  const [labelsOpen, setLabelsOpen] = useState(false);
  const attachments = useMemo(() => new Map(detail.attachments.map(a => [a.id, a])), [detail.attachments]);
  const detach = async (attachment: NetworkAttachment) => {
    try {
      onDetail(await api.detachNetwork(detail.id, attachment.id));
    } catch (e) {
      message.error(t("message.failed", { detail: (e as Error).message }));
    }
  };
  const ethernetEndpoint = (node: NetworkNode) => node.ip
    ? <Endpoint iface={node.interface} ip={node.ip} />
    : <span className="text-fg-muted">{node.interface && `${node.interface} · `}{t("nodeTable.noResolvedIP")}</span>;
  const nodeColumns: ResourceColumn<NetworkNode>[] = [
    {
      title: t("nodeTable.node"),
      dataIndex: "node_name", key: "node", width: 140, role: "name",
      render: (_, n) => <span><Link to="/nodes" state={{ nodeUUID: n.node_uuid }} className="detail-name-cap" title={n.node_name} onClick={(event) => event.stopPropagation()}>{n.node_name}</Link><WarningMark warnings={n.warnings} type={detail.type} /></span>,
    },
    {
      key: "endpointSummary", title: t(cards ? "nodeTable.bootstrapCards" : rails ? "nodeTable.bootstrapPorts" : "nodeTable.endpoint"), width: 220,
      render: (_, n) => rails
        ? <span>{n.ip || t("rail.noBootstrap")} · {t(cards ? "nodeTable.cardCount" : "nodeTable.portCount", { count: n.hcas.length })}</span>
        : ethernetEndpoint(n),
    },
    {
      title: t("nodeTable.roles"), dataIndex: "roles", key: "roles", width: 130,
      filters: detail.roles.map(role => ({ value: role, text: t(`role.${role}`, { defaultValue: role }) })),
      render: (_, n) => <RoleTags roles={n.roles} />,
    },
    {
      title: t("nodeTable.source"), dataIndex: "source", key: "source", width: 150,
      filters: [{ value: "node", text: t("detail.directNode") }, { value: "label", text: t("source.label") }],
      render: (_, n) => n.source === "node" ? t("detail.directNode") : <span title={sourceText(t, n)}>{sourceText(t, n)}</span>,
    },
    {
      key: "time", title: t("detail.attachedTime"), width: 160,
      render: (_, node) => {
        const time = attachments.get(node.attachment_id)?.created_at;
        return time ? formatTime(time) : "—";
      },
    },
    {
      key: "actions", role: "actions", title: t("table.actions"), width: 100,
      render: (_, node) => {
        const attachment = attachments.get(node.attachment_id);
        if (attachment?.target !== "node") return "—";
        return <span className="inline-flex items-center gap-2">
          <TableAction icon="edit" label={t("actions.edit")} onClick={() => onAttach(attachment)} />
          <ConfirmPopover title={t("actions.confirmDetach")} onConfirm={() => detach(attachment)} confirmText={t("actions.detach")} cancelText={t("actions.cancel")} destructive trigger={<TableAction icon="unlink" label={t("actions.detach")} danger />} />
        </span>;
      },
    },
  ];
  const expandedRowRender = (node: NetworkNode) => {
    const attachment = attachments.get(node.attachment_id);
    const layer = node.link_layer;
    const showLayer = layer && layer !== acceleratorFabric(detail.type)?.toLowerCase();
    return <dl className="detail-extra">
      {rails ? (
        <>
          <div>
            <dt>{t("nodeTable.bootstrap")}</dt>
            <dd><BootstrapCell network={detail} node={node} onChanged={onDetail} /></dd>
          </div>
          <div>
            <dt>{railAddressTitle(t, detail.type)}</dt>
            <dd><RailsCell network={detail} node={node} onChanged={onDetail} /></dd>
          </div>
          {showLayer && <div>
            <dt>{t("node.port.linkLayer")}</dt>
            <dd>{t(`linkLayer.${layer}`, { defaultValue: layer })}</dd>
          </div>}
        </>
      ) : (
        <div>
          <dt>{t("nodeTable.endpoint")}</dt>
          <dd>{ethernetEndpoint(node)}</dd>
        </div>
      )}
      {attachment && (attachment.interface || attachment.ip || attachment.hcas.length > 0) && (
        <div style={{ gridColumn: "1 / -1" }}>
          <dt>{t("nodeTable.configuredOverrides")}</dt>
          <dd className="max-h-40 overflow-y-auto">
            {attachment.interface && <div>{t("attach.interface")} · {attachment.interface}</div>}
            {attachment.ip && <div>{rails ? t("nodeTable.bootstrap") : "IP"} · {attachment.ip}</div>}
            {attachment.hcas.length > 0 && <div>{t(cards ? "node.card.name" : "nodeTable.hcas")} · {attachment.hcas.join(", ")}</div>}
          </dd>
        </div>
      )}
    </dl>;
  };

  return (
    <>
      {description && <p className="mb-4 text-body text-fg-muted">{description}</p>}
      <DetailSection title={t("detail.selector")}>
        {rails ? (
          <>
            <Facts items={[{ key: "cidr", label: t("selector.bootstrapCidr"), value: detail.cidr || t("selector.inferredShort") }]} />
            <p className="mt-2 flex items-center gap-1 text-label text-fg-muted">
              {t(cards ? "detail.acceleratorEditHint" : "detail.rdmaEditHint")}
              <HelpTip content={t(cards ? "detail.acceleratorInferredHelp" : "detail.rdmaInferredHelp")} />
            </p>
          </>
        ) : (
          <Facts items={[
            { key: "cidr", label: t("selector.cidr"), value: detail.cidr || "—" },
            { key: "interface", label: t("selector.interface"), value: detail.interface || "—" },
          ]} />
        )}
      </DetailSection>
      <NetworkLoadTargets detail={detail} onAttach={onAttach} onDetach={detach} onManageLabels={() => setLabelsOpen(true)}>
        <div className="network-overview-nodes"><NetworkTargetTable<NetworkNode> networkId={detail.id} kind="nodes" overrides={detail.attachments}
          searchLabel={t(!rails ? "detail.searchEthernetNodes" : cards ? "detail.searchCardNodes" : "detail.searchNodes")}
          toolbarExtra={<Button variant="secondary" size="sm" onClick={() => onAttach(null)}>{t("detail.attachNodes")}</Button>}
          tableId="network-resolved-nodes"
          rowKey="node_uuid"
          columns={nodeColumns}
          data={detail.nodes}
          emptyDescription={t("detail.noNodes")}
          expandable={{ expandedRowRender, expandRowByClick: true }}
        /></div>
      </NetworkLoadTargets>
      {labelsOpen && <NetworkLabelsDialog open detail={detail} onClose={() => setLabelsOpen(false)} onDetail={onDetail} />}
    </>
  );
}
