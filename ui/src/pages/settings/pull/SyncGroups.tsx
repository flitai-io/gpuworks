import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, usePolling, type SyncGroup } from "../../../api";
import type { ResourceColumn } from "../../../components/resourceTable/ResourceTable";
import { Button } from "../../../components/ui/button";
import { HelpTip } from "../../../ui-kit/HelpTip";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { message } from "../../../ui-kit/feedback";
import { EntryActions, PullList, RequirementTags, WRAP_CELL } from "./PullList";
import SyncGroupDrawer from "./SyncGroupDrawer";
import { kibToMiB, pullErrorText } from "./pullFormat";

/**
 * SyncGroups lists the groups of nodes that copy images and models from one
 * another. A node in no group never copies automatically, a node in several
 * may copy from any of them, and the strictest rate of the groups two nodes
 * share applies. An installation starts with one group selecting every node
 * (default-all-nodes), an ordinary group like any other.
 */
export default function SyncGroups() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const groupsQuery = usePolling(() => api.syncGroups(), 0, []);
  const [editing, setEditing] = useState<SyncGroup | "new" | null>(null);
  const [actionError, setActionError] = useState("");

  const remove = async (group: SyncGroup) => {
    setActionError("");
    try {
      await api.deleteSyncGroup(group.id);
      message.success(t("pull.groups.deleted"));
      await groupsQuery.refetch();
    } catch (err) {
      setActionError(pullErrorText(t, tCommon, err));
    }
  };

  const columns: ResourceColumn<SyncGroup>[] = [
    {
      key: "name", role: "name", title: t("pull.groups.name"), width: 220, className: WRAP_CELL,
      render: (_: unknown, group) => (
        <span className="inline-flex flex-wrap items-baseline gap-x-2">
          <span>{group.name}</span>
          <span className="text-fg-muted">#{group.id}</span>
        </span>
      ),
    },
    {
      key: "selector", title: t("pull.groups.selector"), width: 260, className: WRAP_CELL,
      render: (_: unknown, group) => <RequirementTags requirements={group.node_requirements} all={t("pull.rules.allNodes")} />,
    },
    { key: "matched_nodes", title: t("pull.groups.matched"), width: 120 },
    {
      key: "rate_limit_kib_s", title: t("pull.groups.rateLimit"), width: 160, className: WRAP_CELL,
      render: (kib: number) => (kib > 0 ? t("pull.groups.rateShown", { rate: kibToMiB(kib) }) : t("pull.groups.unlimited")),
    },
    {
      key: "actions", role: "actions", title: t("pull.rules.actions"), width: 100,
      render: (_: unknown, group) => (
        <EntryActions
          onEdit={() => setEditing(group)}
          deleteLabel={t("pull.groups.deleteGroup", { name: group.name, id: group.id })}
          confirmTitle={t("pull.groups.deleteConfirm", { name: group.name, id: group.id })}
          confirmBody={t("pull.groups.deleteConfirmBody")}
          onDelete={() => remove(group)}
        />
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="min-w-0 text-body text-fg-muted">{t("pull.groups.intro")} <HelpTip content={t("pull.groups.introHelp")} /></p>
        <Button leadingIcon={ConsoleIcon.add} onClick={() => setEditing("new")}>{t("pull.groups.new")}</Button>
      </div>
      <PullList<SyncGroup>
        tableId="pull-sync-groups"
        label={t("pull.groups.tableLabel")}
        empty={t("pull.groups.empty")}
        columns={columns}
        data={groupsQuery.data?.items ?? []}
        query={groupsQuery}
        actionError={actionError}
        onDismissError={() => setActionError("")}
      />
      {editing && (
        <SyncGroupDrawer
          group={editing === "new" ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            message.success(t("pull.groups.saved"));
            void groupsQuery.refetch();
          }}
        />
      )}
    </div>
  );
}
