// The menu editor's draft (ui/src/pages/settings/menu/menuDraft.ts): the
// edits on the working copy, and the save they turn into, which lists only
// what differs from the default.
import assert from "node:assert/strict";
import test from "node:test";
import {
  addGroup, addItem, customID, customItem, draftOf, findItem, moveGroupBy, moveGroupTo, moveItem, moveItemBy, removeGroup, removeItem,
  replay, resetGroup, resetItem, sameSave, toSave, toggleRole, updateGroup, updateItem,
} from "../src/pages/settings/menu/menuDraft.ts";
import { defaultEditor } from "./helpers/menuEditor.ts";

const editor = defaultEditor(3);
const ids = (draft: ReturnType<typeof draftOf>, group: string) => draft.groups.find((g) => g.id === group)?.items.map((item) => item.id);

test("an untouched draft saves nothing but its revision", () => {
  assert.deepEqual(toSave(draftOf(editor), editor), { revision: 3, landing: "", groups: [], items: [] });
});

test("reordering a group gives each of its entries a place, and nothing else", () => {
  const draft = moveItemBy(draftOf(editor), "monitor", 1);
  assert.deepEqual(ids(draft, "observability"), ["scheduling", "monitor", "analytics", "task_center"]);
  const save = toSave(draft, editor);
  assert.deepEqual(save.groups, []);
  assert.deepEqual(save.items, [
    { id: "scheduling", label: { en: "", zh: "" }, position: 0 },
    { id: "monitor", label: { en: "", zh: "" }, position: 1 },
    { id: "analytics", label: { en: "", zh: "" }, position: 2 },
    { id: "task_center", label: { en: "", zh: "" }, position: 3 },
  ]);
  // Moving back is the default again.
  assert.deepEqual(toSave(moveItemBy(draft, "monitor", -1), editor).items, []);
  // At an end it stays.
  assert.equal(moveItemBy(draft, "scheduling", -1), draft);
  assert.equal(moveItemBy(draft, "task_center", 1), draft);
});

test("moving an entry to another group names the group and places that group's entries; the group it left keeps its order", () => {
  const draft = moveItem(draftOf(editor), "logs", "overview", 0);
  assert.deepEqual(ids(draft, "overview"), ["logs", "dashboard"]);
  assert.deepEqual(ids(draft, "admin"), ["api_keys", "settings", "tenants"]);
  assert.deepEqual(toSave(draft, editor).items, [
    { id: "logs", label: { en: "", zh: "" }, group: "overview", position: 0 },
    { id: "dashboard", label: { en: "", zh: "" }, position: 1 },
  ]);
  assert.equal(moveItem(draft, "nope", "overview", 0), draft);
  assert.equal(moveItem(draft, "logs", "nowhere", 0), draft);
});

test("hiding, renaming and choosing roles are listed per entry", () => {
  let draft = updateItem(draftOf(editor), "gpus", { hidden: true });
  draft = updateItem(draft, "nodes", { label: { en: "Machines", zh: "" } });
  draft = toggleRole(draft, "logs", "user");
  draft = updateGroup(draft, "models", { label: { en: "", zh: "模型" }, hidden: true });
  const save = toSave(draft, editor);
  assert.deepEqual(save.groups, [{ id: "models", label: { en: "", zh: "模型" }, hidden: true }]);
  assert.deepEqual(save.items, [
    { id: "nodes", label: { en: "Machines", zh: "" } },
    { id: "gpus", label: { en: "", zh: "" }, hidden: true },
    { id: "logs", label: { en: "", zh: "" }, roles: ["admin"] },
  ]);
  // Toggling the role back keeps the explicit choice, now of every role.
  assert.deepEqual(findItem(toggleRole(draft, "logs", "user"), "logs")?.item.roles, ["admin", "user"]);
  // Reset brings an entry and a group back to their defaults.
  const reset = resetGroup(resetItem(resetItem(resetItem(draft, editor, "gpus"), editor, "nodes"), editor, "logs"), "models");
  assert.deepEqual(toSave(reset, editor).items, []);
  assert.deepEqual(toSave(reset, editor).groups, []);
});

test("a reset entry goes back to its default group and place", () => {
  let draft = moveItem(draftOf(editor), "gpus", "admin", 0);
  draft = moveItemBy(draft, "networks", -1);
  draft = resetItem(draft, editor, "gpus");
  assert.deepEqual(ids(draft, "compute"), ["providers", "nodes", "gpus", "networks", "storage"]);
  assert.deepEqual(ids(draft, "admin"), ["api_keys", "logs", "settings", "tenants"]);
  assert.equal(resetItem(draft, editor, "nope"), draft);
});

test("custom groups and entries carry everything the server needs, and leave cleanly", () => {
  let draft = addGroup(draftOf(editor), { en: "Mine", zh: "" }, "custom.mine01");
  draft = addItem(draft, "custom.mine01", customItem({ label: { en: "Wiki", zh: "" }, icon: "link", target: { kind: "external", url: "https://wiki.example.com" } }, editor.roles, "custom.wiki01"));
  draft = addItem(draft, "custom.mine01", customItem({ label: { en: "", zh: "离线" }, icon: "nodes", target: { kind: "internal", path: "/nodes?status=offline" } }, editor.roles, "custom.off001"));
  draft = moveItem(draft, "logs", "custom.mine01", 0);
  draft = { ...draft, landing: "custom.off001" };
  const save = toSave(draft, editor);
  assert.equal(save.landing, "custom.off001");
  // A custom group at the end keeps the built-in ones in their default places.
  assert.deepEqual(save.groups, [{ id: "custom.mine01", label: { en: "Mine", zh: "" }, custom: true, position: 7 }]);
  assert.deepEqual(save.items.filter((item) => item.id.startsWith("custom.") || item.id === "logs"), [
    { id: "logs", label: { en: "", zh: "" }, group: "custom.mine01", position: 0 },
    { id: "custom.wiki01", label: { en: "Wiki", zh: "" }, custom: true, icon: "link", target: { kind: "external", url: "https://wiki.example.com" }, group: "custom.mine01", position: 1 },
    { id: "custom.off001", label: { en: "", zh: "离线" }, custom: true, icon: "nodes", target: { kind: "internal", path: "/nodes?status=offline" }, group: "custom.mine01", position: 2 },
  ]);
  // Moved to the top, every group gets its place.
  const top = moveGroupTo(draft, "custom.mine01", 0);
  assert.deepEqual(toSave(top, editor).groups.map((group) => [group.id, group.position]), [
    ["custom.mine01", 0], ["overview", 1], ["observability", 2], ["compute", 3], ["models", 4], ["inference", 5], ["apps", 6], ["admin", 7],
  ]);
  assert.equal(moveGroupBy(top, "custom.mine01", -1), top);
  // Deleting the group deletes its custom entries, sends built-in ones home and drops the landing on them.
  const gone = removeGroup(draft, "custom.mine01");
  assert.equal(gone.groups.some((group) => group.id === "custom.mine01"), false);
  assert.deepEqual(ids(gone, "admin"), ["api_keys", "settings", "tenants", "logs"]);
  assert.equal(gone.landing, "");
  assert.equal(removeGroup(gone, "admin"), gone, "a built-in group is never deleted");
  const lessOne = removeItem(draft, "custom.off001");
  assert.equal(findItem(lessOne, "custom.off001"), undefined);
  assert.equal(lessOne.landing, "");
});

test("saves compare by content, not revision; custom ids follow the server's grammar", () => {
  const a = toSave(draftOf(editor), editor);
  assert.ok(sameSave(a, { ...a, revision: 9 }));
  assert.ok(!sameSave(a, toSave(updateItem(draftOf(editor), "gpus", { hidden: true }), editor)));
  assert.match(customID(), /^custom\.[0-9a-f]{12}$/);
  assert.notEqual(customID(), customID());
});

test("edits replay on another base: theirs stay, mine apply, ones naming what is gone change nothing", () => {
  const theirs = updateItem(draftOf(editor), "batches", { hidden: true });
  const mine = [
    (d: ReturnType<typeof draftOf>) => updateItem(d, "gpus", { hidden: true }),
    (d: ReturnType<typeof draftOf>) => moveItemBy(d, "monitor", 1),
    (d: ReturnType<typeof draftOf>) => removeItem(d, "custom.gone01"),
  ];
  const merged = toSave(replay(theirs, mine), editor);
  assert.deepEqual(merged.items.filter((item) => item.hidden).map((item) => item.id), ["gpus", "batches"]);
  assert.deepEqual(ids(replay(theirs, mine), "observability"), ["scheduling", "monitor", "analytics", "task_center"]);
  assert.equal(replay(theirs, []), theirs);
});
