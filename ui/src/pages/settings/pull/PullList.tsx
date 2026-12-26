import { TableAction } from "@/components/resourceTable/TableAction";
import type { ReactElement } from "react";
import { useTranslation } from "react-i18next";
import type { NodeRequirementsMap } from "../../../api";
import ResourceTable, { type ResourceColumn } from "../../../components/resourceTable/ResourceTable";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { ConfirmPopover } from "../../../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { Notice } from "../../../ui-kit/Notice";
import { requirementChips } from "./pullFormat";


/** Class of a cell whose text must be read whole (an address, a selector, a note): it wraps within its column. */
export const WRAP_CELL = "whitespace-normal [overflow-wrap:anywhere]";

/**
 * PullList is one list of the pull settings: every entry at once, because the
 * order they are matched in is part of what they say. A read that failed is
 * explained with a retry, in place of the list when there is nothing to show
 * and above it otherwise; a refused action is explained until it is dismissed.
 */
export function PullList<T extends { id: number }>({ tableId, label, empty, columns, data, query, actionError, onDismissError }: {
  tableId: string;
  label: string;
  empty: string;
  columns: ResourceColumn<T>[];
  data: T[];
  query: { loading: boolean; data: unknown; error: Error | null; refetch: () => Promise<void> };
  actionError: string;
  onDismissError: () => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const failed = query.error && (
    <Notice
      tone="danger"
      title={t("pull.loadFailed", { detail: query.error.message })}
      action={<Button size="sm" variant="secondary" onClick={() => void query.refetch()}>{t("pull.action.retry")}</Button>}
    />
  );
  return (
    <>
      {data.length > 0 && failed}
      {actionError && (
        <Notice
          tone="danger"
          title={actionError}
          action={<Button size="sm" variant="ghost" iconOnly aria-label={tCommon("actions.close")} onClick={onDismissError}><ConsoleIcon.close size={16} /></Button>}
        />
      )}
      <div role="region" aria-label={label}>
        <ResourceTable<T>
          embedded
          pagination={false}
          tableId={tableId}
          rowKey="id"
          columns={columns}
          data={data}
          loading={query.loading && !query.data}
          error={data.length > 0 ? null : query.error}
          errorContent={failed || undefined}
          emptyDescription={empty}
        />
      </div>
    </>
  );
}

/** The node selector of an entry, one tag per label; none means every node. */
export function RequirementTags({ requirements, all }: { requirements: NodeRequirementsMap; all: string }) {
  const chips = requirementChips(requirements);
  return (
    <span className="flex flex-wrap gap-1">
      {(chips.length === 0 ? [all] : chips).map((chip) => (
        <Badge key={chip} size="sm" className="h-auto min-h-badge-sm whitespace-normal">{chip}</Badge>
      ))}
    </span>
  );
}

/** Where an entry stands in the matching order, with the buttons that move it by one. */
export function OrderCell({ position, first, last, busy, upLabel, downLabel, onMove }: {
  position: number; first: boolean; last: boolean; busy: boolean; upLabel: string; downLabel: string; onMove: (delta: number) => void;
}) {
  const { t } = useTranslation("settings");
  return (
    <span className="inline-flex items-center gap-1">
      <span className="tabular-nums">{position}</span>
      <TableAction icon="up" label={upLabel} hint={busy ? t("rowBusy") : first ? t("firstRow") : undefined} disabled={busy || first} onClick={() => onMove(-1)} />
      <TableAction icon="down" label={downLabel} hint={busy ? t("rowBusy") : last ? t("lastRow") : undefined} disabled={busy || last} onClick={() => onMove(1)} />
    </span>
  );
}

/** Edit and delete, the latter after a confirmation that says what follows. */
export function EntryActions({ before, onEdit, deleteLabel, confirmTitle, confirmBody, onDelete }: {
  before?: ReactElement; onEdit: () => void; deleteLabel: string; confirmTitle: string; confirmBody: string; onDelete: () => Promise<void>;
}) {
  const { t } = useTranslation("settings");
  return (
    <span className="inline-flex items-center gap-1">
      {before}
      <TableAction icon="edit" label={t("pull.action.edit")} onClick={onEdit} />
      <ConfirmPopover
        destructive
        title={confirmTitle}
        confirmText={t("pull.action.delete")}
        cancelText={t("pull.action.cancel")}
        onConfirm={onDelete}
        trigger={<TableAction icon="delete" label={t("pull.action.delete")} aria-label={deleteLabel} />}
      >
        <p className="max-w-80 text-body text-fg-muted">{confirmBody}</p>
      </ConfirmPopover>
    </span>
  );
}
