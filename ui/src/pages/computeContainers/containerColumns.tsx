import type { TFunction } from "i18next";
import { Button } from "../../components/ui/button";
import type { ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { TableAction } from "../../components/resourceTable/TableAction";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import type { ComputeContainer } from "../../computeContainerApi";
import { formatTime } from "../../i18n/datetime";
import { PrivilegedBadge, StateBadge, cardsText, pullText } from "./containerDisplay";
import { containerTerminalPath } from "./terminalPath";
import type { ContainerActions } from "./useContainerActions";

export function containerColumns({ t, actions, open, states, stateFilter }: {
  t: TFunction<"computeContainers">;
  actions: ContainerActions;
  open: (id: string) => void;
  states: { value: string; text: string }[];
  stateFilter: string[];
}): ResourceColumn<ComputeContainer>[] {
  return [
    {
      key: "name", title: t("columns.name"), width: 190, role: "name",
      render: (_: unknown, row) => (
        <span className="inline-flex items-center gap-2">
          <Button variant="link" className="no-underline hover:underline" style={{ padding: 0 }} aria-label={t("list.open", { name: row.name })} onClick={() => open(row.id)}>{row.name}</Button>
          {row.privileged && <PrivilegedBadge />}
        </span>
      ),
    },
    {
      key: "state", title: t("columns.state"), width: 170, filters: states, filterMultiple: false,
      filteredValue: stateFilter.length ? stateFilter : null,
      render: (_: unknown, row) => (
        <span className="inline-flex flex-wrap items-center gap-x-2">
          <StateBadge state={row.state} />
          {row.pull && <span className="text-label text-fg-muted">{pullText(t, row.pull)}</span>}
          {row.queue_ahead != null && <span className="text-label text-fg-muted">{t("queue.ahead", { count: row.queue_ahead })}</span>}
        </span>
      ),
    },
    {
      key: "cards", title: t("columns.cards"), width: 220,
      render: (_: unknown, row) => (
        <>
          <div>{cardsText(t, row.gpu)}</div>
          {row.gpu.indexes.length > 0 && <div className="text-label text-fg-muted">{[row.node, t("cards.indexes", { list: row.gpu.indexes.join(", ") })].filter(Boolean).join(" · ")}</div>}
        </>
      ),
    },
    { key: "image", title: t("columns.image"), width: 180, lines: 2, render: (_: unknown, row) => row.image },
    { key: "owner", title: t("columns.owner"), width: 110, render: (_: unknown, row) => row.owner },
    { key: "created_at", title: t("columns.created"), width: 150, render: (_: unknown, row) => formatTime(row.created_at) },
    {
      key: "actions", title: t("columns.actions"), width: 130, role: "actions",
      render: (_: unknown, row) => <RowActions t={t} row={row} actions={actions} />,
    },
  ];
}

function RowActions({ t, row, actions }: { t: TFunction<"computeContainers">; row: ComputeContainer; actions: ContainerActions }) {
  const can = (action: ComputeContainer["actions"][number]) => row.actions.includes(action);
  const busy = actions.pending === row.id;
  return (
    <span className="inline-flex items-center gap-1">
      {can("connect") && <TableAction label={t("action.terminal")} icon="terminal" onClick={() => window.open(containerTerminalPath(row.id), "_blank", "noopener")} />}
      {can("start") && <TableAction label={t("action.start")} icon="start" disabled={busy} onClick={() => void actions.start(row)} />}
      {can("stop") && (
        <ConfirmPopover title={t("stop.title", { name: row.name })} onConfirm={() => actions.stop(row.id)} trigger={<TableAction label={t(row.state === "waiting" ? "action.leaveQueue" : "action.stop")} icon={row.state === "waiting" ? "cancel" : "stop"} disabled={busy} />}>
          <p>{t("stop.body")}</p>
        </ConfirmPopover>
      )}
      {can("delete") && (
        <ConfirmPopover destructive title={t("delete.title", { name: row.name })} confirmText={t("action.delete")} onConfirm={() => actions.remove(row.id)} trigger={<TableAction label={t("action.delete")} icon="delete" disabled={busy} />}>
          <p>{t("delete.body")}</p>
        </ConfirmPopover>
      )}
    </span>
  );
}
