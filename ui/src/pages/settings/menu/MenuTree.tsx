import { createElement, useRef, useState, type DragEvent } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../../../components/ui/select";
import { Switch } from "../../../components/ui/switch";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import type { MenuText } from "../../../consoleManifest";
import type { MenuEditor, MenuEditorGroup, MenuEditorItem } from "../../../consoleMenuApi";
import { menuLabel } from "../../../app/menu/consoleMenu";
import { menuIcon } from "../../../app/menu/menuIcons";
import { moveGroupBy, moveGroupTo, moveItem, moveItemBy, resetGroup, resetItem, toggleRole, updateGroup, updateItem, type MenuDraft } from "./menuDraft";

/** FieldError is the server's refusal of one entry, shown beside it. */
export interface FieldError {
  id: string;
  field?: string;
  text: string;
}

interface TreeProps {
  draft: MenuDraft;
  editor: MenuEditor;
  error?: FieldError;
  onChange: (draft: MenuDraft) => void;
  onEditItem: (id: string) => void;
  onDeleteItem: (id: string) => void;
  onEditGroup: (id: string) => void;
  onDeleteGroup: (id: string) => void;
}

type Dragged = { kind: "item" | "group"; id: string };
const DRAG_TYPE = "application/x-gpuworks-menu";

/**
 * MenuTree is the menu being edited: every group and entry, hidden ones
 * included, in menu order. Entries and groups move by dragging (an entry
 * dropped on another goes before it, dropped on a group's heading to its
 * end) or, from the keyboard, with each row's up, down and move-to controls.
 */
export default function MenuTree({ draft, editor, error, onChange, onEditItem, onDeleteItem, onEditGroup, onDeleteGroup }: TreeProps) {
  const names = useNames();
  const { t } = names;
  // A ref, not state: the drag events of one gesture arrive before React renders.
  const dragged = useRef<Dragged | null>(null);
  const [over, setOver] = useState<string | null>(null);

  const start = (event: DragEvent, what: Dragged) => {
    event.dataTransfer.effectAllowed = "move";
    event.dataTransfer.setData(DRAG_TYPE, JSON.stringify(what));
    dragged.current = what;
  };
  const end = () => { dragged.current = null; setOver(null); };
  const allow = (event: DragEvent, target: string) => {
    if (!dragged.current) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = "move";
    setOver(target);
  };
  const dropOnItem = (event: DragEvent, group: MenuEditorGroup, index: number) => {
    event.preventDefault();
    event.stopPropagation();
    const what = dragged.current;
    if (what?.kind === "item") onChange(moveItem(draft, what.id, group.id, index));
    end();
  };
  const dropOnGroup = (event: DragEvent, group: MenuEditorGroup, groupIndex: number) => {
    event.preventDefault();
    const what = dragged.current;
    if (what?.kind === "item") onChange(moveItem(draft, what.id, group.id, group.items.length));
    if (what?.kind === "group") onChange(moveGroupTo(draft, what.id, groupIndex));
    end();
  };

  return (
    <ol className="flex list-none flex-col gap-3 ps-0" aria-label={t("editor.treeLabel")}>
      {draft.groups.map((group, groupIndex) => (
        <li
          key={group.id}
          className={`rounded-lg border bg-surface-raised ${over === `g:${group.id}` ? "border-border-brand" : "border-border"}`}
          onDragOver={(event) => allow(event, `g:${group.id}`)}
          onDrop={(event) => dropOnGroup(event, group, groupIndex)}
        >
          <GroupRow
            group={group}
            index={groupIndex}
            count={draft.groups.length}
            draft={draft}
            error={error?.id === group.id ? error : undefined}
            onChange={onChange}
            onEdit={() => onEditGroup(group.id)}
            onDelete={() => onDeleteGroup(group.id)}
            onDragStart={(event) => start(event, { kind: "group", id: group.id })}
            onDragEnd={end}
          />
          <ol className="flex list-none flex-col gap-px px-2 pb-2" aria-label={names.group(group)}>
            {group.items.length === 0 && <li className="px-2 py-1.5 text-label text-fg-subtle">{t("editor.emptyGroup")}</li>}
            {group.items.map((item, itemIndex) => (
              <ItemRow
                key={item.id}
                item={item}
                group={group}
                index={itemIndex}
                draft={draft}
                editor={editor}
                highlighted={over === `i:${item.id}`}
                error={error?.id === item.id ? error : undefined}
                onChange={onChange}
                onEdit={() => onEditItem(item.id)}
                onDelete={() => onDeleteItem(item.id)}
                onDragStart={(event) => start(event, { kind: "item", id: item.id })}
                onDragEnd={end}
                onDragOver={(event) => { event.stopPropagation(); allow(event, `i:${item.id}`); }}
                onDrop={(event) => dropOnItem(event, group, itemIndex)}
              />
            ))}
          </ol>
        </li>
      ))}
    </ol>
  );
}

type T = (key: string, options?: Record<string, unknown>) => string;

/** groupName is a group's name in the editor; the unnamed top group is called the overview. */
function groupName(t: T, group: MenuEditorGroup, common?: T, language = "en"): string {
  const name = common ? menuLabel(common, language, { labelKey: group.label_key, label: group.label }) : group.label.en || group.label.zh;
  return name || t("editor.overviewGroup");
}

function useNames() {
  const { t, i18n } = useTranslation("menu");
  const { t: tc } = useTranslation("common");
  const language = i18n.resolvedLanguage ?? i18n.language ?? "en";
  return {
    t: t as T,
    group: (group: MenuEditorGroup) => groupName(t as T, group, tc as T, language),
    item: (item: MenuEditorItem) => menuLabel(tc, language, { labelKey: item.label_key, label: item.label }),
    defaultItem: (item: MenuEditorItem) => (item.label_key ? tc(item.label_key) : ""),
  };
}

function RenameFields({ label, fallback, onChange, onDone, error }: { label: MenuText; fallback: string; onChange: (label: MenuText) => void; onDone: () => void; error?: FieldError }) {
  const { t } = useTranslation("menu");
  return (
    <div className="flex flex-wrap items-end gap-2 py-1">
      <label className="flex min-w-40 flex-1 flex-col gap-1 text-label">
        <span>{t("editor.nameEn")}</span>
        <Input aria-label={t("editor.nameEn")} value={label.en} placeholder={fallback} aria-invalid={error?.field === "label.en" || undefined}
          onChange={(event) => onChange({ ...label, en: event.target.value })} onKeyDown={(event) => { if (event.key === "Enter") onDone(); }} />
      </label>
      <label className="flex min-w-40 flex-1 flex-col gap-1 text-label">
        <span>{t("editor.nameZh")}</span>
        <Input aria-label={t("editor.nameZh")} value={label.zh} placeholder={fallback} aria-invalid={error?.field === "label.zh" || undefined}
          onChange={(event) => onChange({ ...label, zh: event.target.value })} onKeyDown={(event) => { if (event.key === "Enter") onDone(); }} />
      </label>
      <Button variant="secondary" size="sm" onClick={onDone}>{t("editor.renameDone")}</Button>
    </div>
  );
}

function GroupRow({ group, index, count, draft, error, onChange, onEdit, onDelete, onDragStart, onDragEnd }: {
  group: MenuEditorGroup; index: number; count: number; draft: MenuDraft; error?: FieldError;
  onChange: (draft: MenuDraft) => void; onEdit: () => void; onDelete: () => void;
  onDragStart: (event: DragEvent) => void; onDragEnd: () => void;
}) {
  const names = useNames();
  const { t } = names;
  const [renaming, setRenaming] = useState(false);
  const name = names.group(group);
  const custom = group.source === "custom";
  // The server marks the entry administrators always keep; its group stays shown too.
  const holdsRequired = group.items.some((item) => item.required);
  return (
    <div className="flex flex-col gap-1 border-b border-border-subtle px-3 py-2">
      <div className="flex flex-wrap items-center gap-2">
        <span draggable onDragStart={onDragStart} onDragEnd={onDragEnd} className="cursor-grab text-fg-subtle" aria-hidden="true" title={t("editor.drag")}>⋮⋮</span>
        <span className={`min-w-0 flex-1 truncate font-semibold ${group.hidden ? "text-fg-subtle line-through" : ""}`}>{name}</span>
        {custom && <Badge size="sm">{t("editor.custom")}</Badge>}
        <Switch label={t("editor.showGroup", { name })} labelVisibility="sr-only" checked={!group.hidden} disabled={holdsRequired && !group.hidden}
          onCheckedChange={(shown) => onChange(updateGroup(draft, group.id, { hidden: !shown }))} />
        <Button variant="ghost" size="sm" iconOnly aria-label={t("editor.groupUp", { name })} disabled={index === 0} onClick={() => onChange(moveGroupBy(draft, group.id, -1))}>↑</Button>
        <Button variant="ghost" size="sm" iconOnly aria-label={t("editor.groupDown", { name })} disabled={index === count - 1} onClick={() => onChange(moveGroupBy(draft, group.id, 1))}>↓</Button>
        {custom
          ? <>
            <Button variant="ghost" size="sm" onClick={onEdit} aria-label={t("editor.editGroup", { name })}>{t("editor.edit")}</Button>
            <Button variant="ghost" size="sm" tone="warning" onClick={onDelete} aria-label={t("editor.deleteGroup", { name })}>{t("editor.delete")}</Button>
          </>
          : <>
            <Button variant="ghost" size="sm" onClick={() => setRenaming(!renaming)} aria-label={t("editor.renameGroup", { name })} aria-expanded={renaming}>{t("editor.rename")}</Button>
            <Button variant="ghost" size="sm" onClick={() => onChange(resetGroup(draft, group.id))} aria-label={t("editor.resetGroup", { name })}>{t("editor.reset")}</Button>
          </>}
      </div>
      {renaming && <RenameFields label={group.label} fallback={group.label_key ? name : ""} error={error}
        onChange={(label) => onChange(updateGroup(draft, group.id, { label }))} onDone={() => setRenaming(false)} />}
      {error && <p role="alert" className="text-label text-fg-danger">{error.text}</p>}
    </div>
  );
}

function ItemRow({ item, group, index, draft, editor, highlighted, error, onChange, onEdit, onDelete, onDragStart, onDragEnd, onDragOver, onDrop }: {
  item: MenuEditorItem; group: MenuEditorGroup; index: number; draft: MenuDraft; editor: MenuEditor; highlighted: boolean; error?: FieldError;
  onChange: (draft: MenuDraft) => void; onEdit: () => void; onDelete: () => void;
  onDragStart: (event: DragEvent) => void; onDragEnd: () => void; onDragOver: (event: DragEvent) => void; onDrop: (event: DragEvent) => void;
}) {
  const names = useNames();
  const { t } = names;
  const [renaming, setRenaming] = useState(false);
  const name = names.item(item);
  const custom = item.source === "custom";
  const target = item.target.kind === "external" ? item.target.url : item.target.path;
  return (
    <li
      className={`flex flex-col gap-1 rounded-md px-2 py-1.5 ${highlighted ? "bg-surface-hover" : ""}`}
      onDragOver={onDragOver}
      onDrop={onDrop}
      aria-label={name}
    >
      <div className="flex flex-wrap items-center gap-2">
        <span draggable onDragStart={onDragStart} onDragEnd={onDragEnd} className="cursor-grab text-fg-subtle" aria-hidden="true" title={t("editor.drag")}>⋮⋮</span>
        <span className="text-fg-muted" aria-hidden="true">{createElement(menuIcon(item.icon), { size: 16, strokeWidth: 1.5 })}</span>
        <span className="flex min-w-32 flex-1 flex-col">
          <span className={`truncate ${item.hidden ? "text-fg-subtle line-through" : ""}`}>{name}</span>
          <span className="truncate text-label text-fg-subtle">
            {item.target.kind === "external" && <ConsoleIcon.external size={12} strokeWidth={1.5} role="img" aria-label={t("editor.external")} className="me-1 inline" />}
            {target}
          </span>
        </span>
        {item.source === "contributed" && <Badge size="sm">{t("editor.contributed")}</Badge>}
        {custom && <Badge size="sm">{t("editor.custom")}</Badge>}
        <span className="flex items-center gap-1" role="group" aria-label={t("editor.rolesOf", { name })}>
          {editor.roles.map((role) => {
            const allowed = item.allowed_roles.includes(role);
            const shown = item.roles.includes(role);
            const locked = !allowed || (item.required && role === "admin");
            return (
              <Button key={role} variant={shown ? "primary" : "secondary"} size="xs" aria-pressed={shown} disabled={locked}
                aria-label={t("editor.roleFor", { role: t(`roles.${role}`, { defaultValue: role }), name })}
                onClick={() => onChange(toggleRole(draft, item.id, role))}>
                {t(`roles.${role}`, { defaultValue: role })}
              </Button>
            );
          })}
        </span>
        <Switch label={t("editor.showItem", { name })} labelVisibility="sr-only" checked={!item.hidden} disabled={item.required && !item.hidden}
          onCheckedChange={(shown) => onChange(updateItem(draft, item.id, { hidden: !shown }))} />
        <Button variant="ghost" size="sm" iconOnly aria-label={t("editor.itemUp", { name })} disabled={index === 0} onClick={() => onChange(moveItemBy(draft, item.id, -1))}>↑</Button>
        <Button variant="ghost" size="sm" iconOnly aria-label={t("editor.itemDown", { name })} disabled={index === group.items.length - 1} onClick={() => onChange(moveItemBy(draft, item.id, 1))}>↓</Button>
        <Select size="sm" value="" onValueChange={(to) => { if (to) onChange(moveItem(draft, item.id, to, Number.MAX_SAFE_INTEGER)); }}>
          <SelectTrigger aria-label={t("editor.moveTo", { name })} placeholder={t("editor.moveToShort")} contentSized />
          <SelectContent>
            {draft.groups.filter((g) => g.id !== group.id).map((g) => <SelectItem key={g.id} value={g.id}>{names.group(g)}</SelectItem>)}
          </SelectContent>
        </Select>
        {custom
          ? <>
            <Button variant="ghost" size="sm" onClick={onEdit} aria-label={t("editor.editItem", { name })}>{t("editor.edit")}</Button>
            <Button variant="ghost" size="sm" tone="warning" onClick={onDelete} aria-label={t("editor.deleteItem", { name })}>{t("editor.delete")}</Button>
          </>
          : <>
            <Button variant="ghost" size="sm" onClick={() => setRenaming(!renaming)} aria-label={t("editor.renameItem", { name })} aria-expanded={renaming}>{t("editor.rename")}</Button>
            <Button variant="ghost" size="sm" onClick={() => onChange(resetItem(draft, editor, item.id))} aria-label={t("editor.resetItem", { name })}>{t("editor.reset")}</Button>
          </>}
      </div>
      {renaming && <RenameFields label={item.label} fallback={names.defaultItem(item)} error={error}
        onChange={(label) => onChange(updateItem(draft, item.id, { label }))} onDone={() => setRenaming(false)} />}
      {error && <p role="alert" className="text-label text-fg-danger">{error.text}</p>}
    </li>
  );
}
