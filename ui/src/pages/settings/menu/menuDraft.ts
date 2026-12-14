// The menu editor's working copy and the edits on it. A draft is the
// server's editable model (GET /console/menu) changed in place; toSave turns
// it into the save the server expects: only what differs from the default,
// keyed by the entries' stable ids. Nothing here decides what is allowed: the
// server validates the save (and the preview) and says what is wrong.
import type { MenuTarget, MenuText } from "../../../consoleManifest";
import type { MenuEditor, MenuEditorGroup, MenuEditorItem, MenuGroupChange, MenuItemChange, MenuSave } from "../../../consoleMenuApi";

export interface MenuDraft {
  landing: string;
  groups: MenuEditorGroup[];
}

/**
 * Edit is one change to a draft, kept as a function of the draft it applies
 * to, so the editor can replay its edits on another base (a menu another
 * administrator saved meanwhile). An edit naming an entry the base no longer
 * has changes nothing.
 */
export type Edit = (draft: MenuDraft) => MenuDraft;

/** replay applies edits in order to base. */
export function replay(base: MenuDraft, edits: readonly Edit[]): MenuDraft {
  return edits.reduce((draft, edit) => edit(draft), base);
}

const EMPTY_TEXT: MenuText = { en: "", zh: "" };

/** draftOf is a fresh working copy of the server's model. */
export function draftOf(editor: MenuEditor): MenuDraft {
  return {
    landing: editor.landing,
    groups: editor.groups.map((group) => ({ ...group, label: { ...group.label }, items: group.items.map((item) => ({ ...item, label: { ...item.label }, roles: [...item.roles] })) })),
  };
}

function mapGroups(draft: MenuDraft, fn: (group: MenuEditorGroup) => MenuEditorGroup): MenuDraft {
  return { ...draft, groups: draft.groups.map(fn) };
}

/** findItem returns an item and the group it is in now. */
export function findItem(draft: MenuDraft, id: string): { group: MenuEditorGroup; item: MenuEditorItem; index: number } | undefined {
  for (const group of draft.groups) {
    const index = group.items.findIndex((item) => item.id === id);
    if (index >= 0) return { group, item: group.items[index], index };
  }
  return undefined;
}

/** moveItem puts an item at index of a group (at its end when index is past it). */
export function moveItem(draft: MenuDraft, id: string, toGroup: string, index: number): MenuDraft {
  const found = findItem(draft, id);
  if (!found || !draft.groups.some((group) => group.id === toGroup)) return draft;
  const without = mapGroups(draft, (group) => ({ ...group, items: group.items.filter((item) => item.id !== id) }));
  return mapGroups(without, (group) => {
    if (group.id !== toGroup) return group;
    const items = [...group.items];
    items.splice(Math.max(0, Math.min(index, items.length)), 0, found.item);
    return { ...group, items };
  });
}

/** moveItemBy moves an item up (-1) or down (+1) within its group; at an end it stays. */
export function moveItemBy(draft: MenuDraft, id: string, delta: number): MenuDraft {
  const found = findItem(draft, id);
  if (!found) return draft;
  const to = found.index + delta;
  if (to < 0 || to >= found.group.items.length) return draft;
  return moveItem(draft, id, found.group.id, to);
}

/** moveGroupBy moves a group up (-1) or down (+1) among the groups. */
export function moveGroupBy(draft: MenuDraft, id: string, delta: number): MenuDraft {
  const from = draft.groups.findIndex((group) => group.id === id);
  const to = from + delta;
  if (from < 0 || to < 0 || to >= draft.groups.length) return draft;
  const groups = [...draft.groups];
  const [moved] = groups.splice(from, 1);
  groups.splice(to, 0, moved);
  return { ...draft, groups };
}

/** moveGroupTo puts a group at index among the groups. */
export function moveGroupTo(draft: MenuDraft, id: string, index: number): MenuDraft {
  const from = draft.groups.findIndex((group) => group.id === id);
  if (from < 0) return draft;
  return moveGroupBy(draft, id, Math.max(0, Math.min(index, draft.groups.length - 1)) - from);
}

/** updateItem changes an item's fields. */
export function updateItem(draft: MenuDraft, id: string, patch: Partial<MenuEditorItem>): MenuDraft {
  return mapGroups(draft, (group) => ({ ...group, items: group.items.map((item) => (item.id === id ? { ...item, ...patch } : item)) }));
}

/** updateGroup changes a group's fields. */
export function updateGroup(draft: MenuDraft, id: string, patch: Partial<MenuEditorGroup>): MenuDraft {
  return mapGroups(draft, (group) => (group.id === id ? { ...group, ...patch } : group));
}

/** toggleRole shows the item to role, or stops showing it; the choice replaces the default. */
export function toggleRole(draft: MenuDraft, id: string, role: string): MenuDraft {
  const found = findItem(draft, id);
  if (!found) return draft;
  const has = found.item.roles.includes(role);
  const roles = found.item.allowed_roles.filter((r) => (r === role ? !has : found.item.roles.includes(r)));
  return updateItem(draft, id, { roles, roles_set: true });
}

/** customID is a fresh id for a custom group or item, in the server's grammar. */
export function customID(): string {
  const bytes = new Uint8Array(6);
  crypto.getRandomValues(bytes);
  return `custom.${[...bytes].map((b) => b.toString(16).padStart(2, "0")).join("")}`;
}

/** addGroup adds a custom group at the end. */
export function addGroup(draft: MenuDraft, label: MenuText, id = customID()): MenuDraft {
  return { ...draft, groups: [...draft.groups, { id, source: "custom", label, hidden: false, items: [] }] };
}

export interface CustomItemFields {
  label: MenuText;
  icon: string;
  target: MenuTarget;
}

/** customItem is a new custom item, shown to every role. */
export function customItem(fields: CustomItemFields, roles: string[], id = customID()): MenuEditorItem {
  return { id, source: "custom", label: fields.label, icon: fields.icon, target: fields.target, hidden: false, roles: [...roles], roles_set: false, allowed_roles: [...roles] };
}

/** addItem puts an item at the end of a group. */
export function addItem(draft: MenuDraft, groupId: string, item: MenuEditorItem): MenuDraft {
  return mapGroups(draft, (group) => (group.id === groupId ? { ...group, items: [...group.items, item] } : group));
}

/** removeItem deletes a custom item. */
export function removeItem(draft: MenuDraft, id: string): MenuDraft {
  return { ...mapGroups(draft, (group) => ({ ...group, items: group.items.filter((item) => item.id !== id) })), landing: draft.landing === id ? "" : draft.landing };
}

/**
 * removeGroup deletes a custom group: its custom items go with it, and the
 * entries it held that have a default group go back to the end of it.
 */
export function removeGroup(draft: MenuDraft, id: string): MenuDraft {
  const group = draft.groups.find((g) => g.id === id);
  if (!group || group.source !== "custom") return draft;
  let next: MenuDraft = { ...draft, groups: draft.groups.filter((g) => g.id !== id) };
  for (const item of group.items) {
    if (item.default_group) next = addItem(next, item.default_group, item);
    else if (next.landing === item.id) next = { ...next, landing: "" };
  }
  return next;
}

/** resetItem returns an item to its defaults: name, visibility and place. */
export function resetItem(draft: MenuDraft, editor: MenuEditor, id: string): MenuDraft {
  const found = findItem(draft, id);
  if (!found || !found.item.default_group) return draft;
  const item = found.item;
  let next = updateItem(draft, id, { label: { ...EMPTY_TEXT }, hidden: false, roles: [...item.allowed_roles], roles_set: false });
  const home = item.default_group ?? "";
  const defaults = editor.defaults.find((group) => group.id === home)?.items ?? [];
  const before = defaults.slice(0, defaults.indexOf(id));
  const target = next.groups.find((group) => group.id === home);
  if (!target) return next;
  const members = target.items.filter((entry) => entry.id !== id);
  // Right after the last of its default predecessors that is in the group now.
  let at = 0;
  members.forEach((entry, i) => { if (before.includes(entry.id)) at = i + 1; });
  next = moveItem(next, id, home, at);
  return next;
}

/** resetGroup returns a built-in group's name and visibility to the default. */
export function resetGroup(draft: MenuDraft, id: string): MenuDraft {
  return updateGroup(draft, id, { label: { ...EMPTY_TEXT }, hidden: false });
}

const sameOrder = (a: string[], b: string[]) => a.length === b.length && a.every((id, i) => id === b[i]);
const hasLabel = (label: MenuText) => Boolean(label.en || label.zh);

/**
 * toSave is the draft as the server's save: only what differs from the
 * default. Groups and items carry a position only where their order is no
 * longer the default one (then every member of that list does, so the order
 * is exact); an item carries its group only when it left its default one.
 */
export function toSave(draft: MenuDraft, editor: MenuEditor): MenuSave {
  const defaultGroupOrder = editor.defaults.map((group) => group.id);
  const builtinOrder = draft.groups.filter((group) => group.source !== "custom").map((group) => group.id);
  const firstCustom = draft.groups.findIndex((group) => group.source === "custom");
  const customsLast = firstCustom < 0 || draft.groups.slice(firstCustom).every((group) => group.source === "custom");
  const groupsReordered = !sameOrder(builtinOrder, defaultGroupOrder.filter((id) => builtinOrder.includes(id))) || !customsLast;

  const groups: MenuGroupChange[] = [];
  const items: MenuItemChange[] = [];
  draft.groups.forEach((group, groupIndex) => {
    const custom = group.source === "custom";
    const change: MenuGroupChange = { id: group.id, label: { ...group.label } };
    if (custom) change.custom = true;
    if (groupsReordered || custom) change.position = groupIndex;
    if (group.hidden) change.hidden = true;
    if (custom || group.hidden || hasLabel(group.label) || change.position !== undefined) groups.push(change);

    const ids = group.items.map((item) => item.id);
    const defaults = (editor.defaults.find((d) => d.id === group.id)?.items ?? []).filter((id) => ids.includes(id));
    const reordered = !sameOrder(ids, defaults) || group.items.some((item) => item.default_group !== group.id);
    group.items.forEach((item, itemIndex) => {
      const itemCustom = item.source === "custom";
      const ch: MenuItemChange = { id: item.id, label: { ...item.label } };
      if (itemCustom) {
        ch.custom = true;
        ch.icon = item.icon;
        ch.target = { ...item.target };
      }
      if (itemCustom || item.default_group !== group.id) ch.group = group.id;
      if (reordered) ch.position = itemIndex;
      if (item.hidden) ch.hidden = true;
      if (item.roles_set) ch.roles = [...item.roles];
      if (itemCustom || ch.group !== undefined || ch.position !== undefined || item.hidden || hasLabel(item.label) || item.roles_set) items.push(ch);
    });
  });
  return { revision: editor.revision, landing: draft.landing, groups, items };
}

/** sameSave reports whether two saves would store the same customization. */
export function sameSave(a: MenuSave, b: MenuSave): boolean {
  return JSON.stringify({ ...a, revision: 0 }) === JSON.stringify({ ...b, revision: 0 });
}
