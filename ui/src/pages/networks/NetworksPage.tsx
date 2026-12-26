import { TableAction } from "@/components/resourceTable/TableAction";
import { useState } from "react";
import { Link } from "react-router-dom";
import { numericDetailID, useDetailParam } from "../../components/detail/useDetailParam";
import NetworkDetailDrawer from "./NetworkDetailDrawer";
import { networkDetailPath } from "./networkLinks";
import { useTranslation } from "react-i18next";
import { api, useEventPayload, useEvents, usePolling } from "../../api";
import type { Network, NetworkList } from "../../networkTypes";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import PageHeader from "../../components/PageHeader";
import NetworkFormModal from "./NetworkFormModal";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { HelpTip } from "../../ui-kit/HelpTip";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { useIcon } from "../../lib/icon-context";
import { RoleTags, SelectorSummary, TypeTag, WarningMark, networkName } from "./networkDisplay";

export function AttachmentTags({ network }: { network: Network }) {
  const { t } = useTranslation("networks");
  if (network.builtin) return <Badge size="sm">{t("management.attachedTo")}</Badge>;
  if (network.attachments.length === 0) return <span>—</span>;
  if (network.attachments.length > 5) {
    const nodes = network.attachments.filter(a => a.target === "node").length;
    const labels = network.attachments.length - nodes;
    const summary = [
      nodes > 0 && t("table.attachmentNodes", { count: nodes }),
      labels > 0 && t("table.attachmentLabels", { count: labels }),
    ].filter(Boolean).join(" · ");
    return <Link to={networkDetailPath(network.id)}>{summary}</Link>;
  }
  return (
    <span className="inline-flex flex-wrap gap-1">
      {network.attachments.map((a) => (
        <Badge size="sm" key={a.id}>
          {a.target === "node" ? (a.node_name || a.node_uuid) : `${a.label_key}=${a.label_value ?? ""}`}
          {a.target === "label" && <span className="ml-1 text-fg-muted">{t("source.label")}</span>}
        </Badge>
      ))}
    </span>
  );
}

// The node event reason of an agent's routine status report
// (store.NodeChangeStatus on the server).
const NODE_STATUS_REPORT = "status";

export default function NetworksPage() {
  const { t } = useTranslation("networks");
  const GuideIcon = useIcon("info");
  const detail = useDetailParam("network");
  const detailID = numericDetailID(detail.id);
  const [managementRevision, setManagementRevision] = useState(0);
  // The list changes when a network or a node it resolves against does, so
  // it reads again on those events instead of on a timer. A node's routine
  // status report, which every agent sends once a minute, is left out: the
  // list would otherwise be read again every few seconds on a large fleet.
  const { data, refetch, refresh, loading, error, updatedAt } = usePolling<NetworkList>(api.networks, 0);
  const refreshOnChange = () => {
    void refresh();
    // A node switch can change without changing the union in the list.
    if (detailID === 0) setManagementRevision(previous => previous + 1);
  };
  useEvents("network", refreshOnChange);
  useEventPayload("node", (event) => {
    if (event.reason !== NODE_STATUS_REPORT) refreshOnChange();
  });
  const [editing, setEditing] = useState<Network | null>(null);
  const [formOpen, setFormOpen] = useState(false);

  const remove = async (network: Network) => {
    try {
      await api.deleteNetwork(network.id);
      message.success(t("message.deleted"));
      refetch();
    } catch (e) {
      message.error(t("message.failed", { detail: (e as Error).message }));
    }
  };

  const columns: ResourceColumn<Network>[] = [
    { key: "name", role: "name", title: t("table.name"), width: 220, sortValue: (n) => networkName(t, n), render: (_, n) => <Link to={networkDetailPath(n.id)}>{networkName(t, n)}</Link> },
    { key: "roles", title: t("table.roles"), width: 200, render: (_, n) => <RoleTags roles={n.carried_roles ?? n.roles} /> },
    {
      key: "type",
      title: t("table.type"),
      width: 130,
      sortValue: (n) => n.type,
      filters: [...new Set((data?.items ?? []).map((n) => n.type))].map((type) => ({ value: type, text: type })),
      onFilter: (value, n) => n.type === value,
      render: (_, n) => <TypeTag type={n.type} />,
    },
    { key: "selector", title: t("table.selector"), width: 220, render: (_, n) => n.builtin ? <span className="text-fg-muted">{t("management.selector")}</span> : <SelectorSummary network={n} /> },
    { key: "attachments", title: t("table.attachedTo"), width: 220, render: (_, n) => <AttachmentTags network={n} /> },
    {
      key: "nodes",
      title: t("table.nodes"),
      width: 110,
      sortValue: (n) => n.resolved_node_count,
      render: (_, n) => (
        <span>
          {n.resolved_node_count}
          {n.warning_node_count > 0 && <WarningMark summary={t("warning.summary", { count: n.warning_node_count })} />}
        </span>
      ),
    },
    {
      key: "actions",
      role: "actions",
      title: t("table.actions"),
      width: 132,
      render: (_, n) => (
        <span className="inline-flex items-center gap-0.5">
          <TableAction icon="manifest" label={t("actions.detail")} onClick={() => detail.open(n.id)} />
          {/* The management network is built in: it is neither edited nor deleted. */}
          {!n.builtin && (
            <>
              <TableAction icon="edit" label={t("actions.edit")} onClick={() => { setEditing(n); setFormOpen(true); }} />
              <ConfirmPopover
                destructive
                title={t("actions.confirmDelete", { name: n.name })}
                confirmText={t("actions.delete")}
                cancelText={t("actions.cancel")}
                onConfirm={() => remove(n)}
                trigger={<TableAction icon="delete" danger label={t("actions.delete")} />}
              />
            </>
          )}
        </span>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        title={t("title")}
        description={t("description")}
        extra={
          <>
            <Button asChild variant="secondary" leadingIcon={GuideIcon}>
              <Link to="/networks/guide">{t("topology.guide")}</Link>
            </Button>
            <Button variant="primary" onClick={() => { setEditing(null); setFormOpen(true); }}>{t("actions.create")}</Button>
          </>
        }
      />
      <ResourceTable<Network>
        tableId="networks"
        rowKey="id"
        columns={columns}
        data={data?.items ?? []}
        loading={loading}
        error={error}
        search={{ label: t("search"), emptyDescription: t("noMatch"), text: (n) => [networkName(t, n), n.cidr, n.interface,
          ...n.attachments.map((a) => a.target === "node" ? a.node_name || a.node_uuid : `${a.label_key}=${a.label_value ?? ""}`)] }}
        onRefresh={refetch}
        updatedAt={updatedAt}
        emptyDescription={t("empty")}
      />
      <Notice className="mt-4" title={<>{t("fallbackNote")} <HelpTip content={t("fallbackHelp")} /></>} />
      <NetworkFormModal
        open={formOpen}
        network={editing}
        roleOptions={data?.roles ?? []}
        typeOptions={data?.types ?? []}
        typeRoles={data?.type_roles}
        onClose={() => setFormOpen(false)}
        onSaved={(saved) => {
          setFormOpen(false);
          refetch();
          if (!editing) detail.open(saved.id);
        }}
      />
      <NetworkDetailDrawer
        id={detailID}
        managementRevision={managementRevision}
        tab={detail.tab}
        onTab={detail.setTab}
        onClose={() => detail.open(null)}
        onChanged={refetch}
      />
    </>
  );
}
