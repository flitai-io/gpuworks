import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, usePolling, type PullProxy } from "../../../api";
import type { ResourceColumn } from "../../../components/resourceTable/ResourceTable";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { HelpTip } from "../../../ui-kit/HelpTip";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { message } from "../../../ui-kit/feedback";
import { EntryActions, OrderCell, PullList, RequirementTags, WRAP_CELL } from "./PullList";
import PullProxyDrawer from "./PullProxyDrawer";
import PullProxyPreview from "./PullProxyPreview";
import { moved, pullErrorText } from "./pullFormat";

/**
 * PullProxies lists the proxy entries in the order they are matched: a node
 * uses the first entry whose node requirements it meets, at most one, and
 * none means its agent keeps its own environment. Credentials are never
 * shown, only whether a password is stored.
 */
export default function PullProxies() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const query = usePolling(() => api.pullProxies(), 0, []);
  const [proxies, setProxies] = useState<PullProxy[]>([]);
  const [editing, setEditing] = useState<PullProxy | "new" | null>(null);
  const [ordering, setOrdering] = useState(false);
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    if (query.data) setProxies(query.data.items);
  }, [query.data]);

  const reorder = async (index: number, delta: number) => {
    const next = moved(proxies, index, delta);
    if (next === proxies) return;
    setOrdering(true);
    setActionError("");
    try {
      const result = await api.orderPullProxies(next.map((proxy) => proxy.id));
      setProxies(result.items);
    } catch (err) {
      setActionError(pullErrorText(t, tCommon, err));
    } finally {
      setOrdering(false);
    }
  };

  const remove = async (proxy: PullProxy) => {
    setActionError("");
    try {
      await api.deletePullProxy(proxy.id);
      message.success(t("pull.proxies.deleted"));
      await query.refetch();
    } catch (err) {
      setActionError(pullErrorText(t, tCommon, err));
    }
  };

  const dash = <span className="text-fg-muted">{t("pull.proxies.none")}</span>;
  const address = (value: string) => (value ? <code className="font-mono text-body">{value}</code> : dash);

  const columns: ResourceColumn<PullProxy>[] = [
    {
      key: "order", title: t("pull.proxies.order"), width: 120,
      render: (_: unknown, proxy, index) => (
        <OrderCell
          position={proxy.position + 1}
          first={index === 0}
          last={index === proxies.length - 1}
          busy={ordering}
          upLabel={t("pull.proxies.moveUp", { n: proxy.position + 1 })}
          downLabel={t("pull.proxies.moveDown", { n: proxy.position + 1 })}
          onMove={(delta) => void reorder(index, delta)}
        />
      ),
    },
    { key: "http_proxy", title: t("pull.proxies.httpProxy"), width: 220, className: WRAP_CELL, render: address },
    { key: "https_proxy", title: t("pull.proxies.httpsProxy"), width: 220, className: WRAP_CELL, render: address },
    { key: "no_proxy", title: t("pull.proxies.noProxy"), width: 200, className: WRAP_CELL, render: (value: string) => value || dash },
    {
      key: "user", title: t("pull.proxies.user"), width: 140, className: WRAP_CELL,
      render: (_: unknown, proxy) =>
        proxy.username || proxy.has_password ? (
          <span className="flex flex-col items-start gap-0.5">
            {proxy.username && <span>{proxy.username}</span>}
            {proxy.has_password && <Badge size="sm" color="blue">{t("pull.proxies.passwordSet")}</Badge>}
          </span>
        ) : dash,
    },
    {
      key: "control_plane", title: t("pull.proxies.controlPlane"), width: 200,
      render: (on: boolean) => (on ? <Badge size="sm" color="indigo" className="h-auto min-h-badge-sm whitespace-normal">{t("pull.proxies.controlPlane")}</Badge> : dash),
    },
    {
      key: "nodes", title: t("pull.proxies.appliesTo"), width: 200, className: WRAP_CELL,
      render: (_: unknown, proxy) => (
        <span className="flex flex-col gap-1">
          <RequirementTags requirements={proxy.node_requirements} all={t("pull.proxies.allNodes")} />
          <span className="text-fg-muted">{t("pull.proxies.matchedNodes", { count: proxy.matched_nodes })}</span>
        </span>
      ),
    },
    { key: "note", title: t("pull.proxies.note"), width: 180, className: WRAP_CELL, render: (note: string) => (note ? <span className="text-fg-muted">{note}</span> : dash) },
    {
      key: "actions", role: "actions", title: t("pull.proxies.actions"), width: 100,
      render: (_: unknown, proxy) => (
        <EntryActions
          onEdit={() => setEditing(proxy)}
          deleteLabel={t("pull.proxies.deleteProxy", { n: proxy.position + 1 })}
          confirmTitle={t("pull.proxies.deleteConfirm")}
          confirmBody={t("pull.proxies.deleteConfirmBody")}
          onDelete={() => remove(proxy)}
        />
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="min-w-0 text-body text-fg-muted">{t("pull.proxies.intro")} <HelpTip content={t("pull.proxies.introHelp")} /></p>
        <Button leadingIcon={ConsoleIcon.add} onClick={() => setEditing("new")}>{t("pull.proxies.new")}</Button>
      </div>
      <PullProxyPreview refreshKey={proxies} />
      <PullList<PullProxy>
        tableId="pull-proxies"
        label={t("pull.proxies.tableLabel")}
        empty={t("pull.proxies.empty")}
        columns={columns}
        data={proxies}
        query={query}
        actionError={actionError}
        onDismissError={() => setActionError("")}
      />
      {editing && (
        <PullProxyDrawer
          proxy={editing === "new" ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            message.success(t("pull.proxies.saved"));
            void query.refetch();
          }}
        />
      )}
    </div>
  );
}
