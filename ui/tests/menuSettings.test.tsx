// Menu management (ui/src/pages/settings/menu/MenuSettings.tsx and its tree,
// dialogs and preview) as an administrator meets it: the editable model the
// server answers, edits by keyboard-reachable controls, the save it sends,
// the server's refusals shown where they belong, the conflict flow and reset.
// The server is a stub of consoleMenuApi that records what it is sent.
import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
dom.window.HTMLElement.prototype.setPointerCapture = () => {};
dom.window.HTMLElement.prototype.hasPointerCapture = () => false;
dom.window.HTMLElement.prototype.scrollIntoView = () => {};
for (const name of ["HTMLAnchorElement", "KeyboardEvent", "PointerEvent", "MouseEvent", "FocusEvent", "Event", "CustomEvent", "DocumentFragment", "Text", "HTMLDivElement", "HTMLSpanElement"] as const) {
  if (dom.window[name]) Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
if (!("getAnimations" in dom.window.Element.prototype)) {
  Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
}
// Base UI's frame scheduler is process-wide; helpers/dom.ts drops a finished test's frames.
const { resetAnimationFrameScheduler } = await import("@base-ui/utils/useAnimationFrame");

const read = (lang: string, ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/${lang}/${ns}.json`, import.meta.url), "utf8"));
const en = { common: read("en", "common"), menu: read("en", "menu"), tenants: read("en", "tenants"), tasks: read("en", "tasks"), apps: read("en", "apps") };
const i18n = createInstance();
await i18n.use(initReactI18next).init({ lng: "en", fallbackLng: "en", resources: { en }, defaultNS: "common", interpolation: { escapeValue: false } });
const t = en.menu;
const nav = en.common.navigation;

const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter } = await import("react-router-dom");
const { consoleMenuApi } = await import("../src/consoleMenuApi.ts");
const { consoleManifestApi } = await import("../src/consoleManifest.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: MenuSettings } = await import("../src/pages/settings/menu/MenuSettings.tsx");
const { FeedbackHost } = await import("../src/ui-kit/feedback/index.tsx");
const { defaultEditor } = await import("./helpers/menuEditor.ts");
const { manifestWithMenu } = await import("./helpers/consoleMenu.ts");
type MenuSave = import("../src/consoleMenuApi.ts").MenuSave;
type MenuEditor = import("../src/consoleMenuApi.ts").MenuEditor;

const original = { ...consoleMenuApi };
const originalManifest = consoleManifestApi.manifest;
let saves: MenuSave[] = [];
let resets: number[] = [];
let previews = 0;
let served: MenuEditor = defaultEditor();

beforeEach(() => {
  resetAnimationFrameScheduler();
  saves = [];
  resets = [];
  previews = 0;
  served = defaultEditor();
  consoleMenuApi.editor = async () => structuredClone(served);
  consoleMenuApi.save = async (body) => { saves.push(structuredClone(body)); served = { ...defaultEditor(body.revision + 1), updated_by: "admin", updated_at: "2026-12-01T08:00:00Z" }; return structuredClone(served); };
  consoleMenuApi.reset = async (revision) => { resets.push(revision); served = defaultEditor(revision + 1); return structuredClone(served); };
  consoleMenuApi.preview = async () => { previews++; return { roles: [{ role: "admin", menu: manifestWithMenu().menu }, { role: "user", menu: manifestWithMenu().menu }] }; };
  consoleManifestApi.manifest = async () => manifestWithMenu();
});
afterEach(() => {
  cleanup();
  Object.assign(consoleMenuApi, original);
  consoleManifestApi.manifest = originalManifest;
});
after(() => {
  closeChannels();

});

async function open() {
  render(<I18nextProvider i18n={i18n}><MemoryRouter><MenuSettings /><a href="/nodes">Elsewhere</a></MemoryRouter><FeedbackHost /></I18nextProvider>);
  return screen.findByRole("list", { name: t.editor.treeLabel });
}
const row = (name: string) => screen.getByRole("listitem", { name });
const saveButton = () => screen.getByRole("button", { name: t.editor.save });

test("loading, then a failed read with a retry, then the menu as the server sent it", async () => {
  let fail = true;
  consoleMenuApi.editor = async () => {
    if (fail) throw new Error("server unreachable");
    return structuredClone(served);
  };
  render(<I18nextProvider i18n={i18n}><MemoryRouter><MenuSettings /></MemoryRouter></I18nextProvider>);
  assert.ok(screen.getByText(t.editor.loading));
  assert.ok(await screen.findByText("server unreachable"));
  fail = false;
  await userEvent.setup().click(screen.getByRole("button", { name: t.editor.retry }));
  const tree = await screen.findByRole("list", { name: t.editor.treeLabel });
  assert.ok(within(tree).getByRole("list", { name: nav.groups.compute }));
  assert.ok(row(nav.nodes));
  assert.ok(screen.getByText(t.editor.neverSaved));
  assert.equal((saveButton() as HTMLButtonElement).disabled, true, "nothing to save yet");
});

test("reordering with the keyboard controls saves only the reordered group's places", async () => {
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("button", { name: `Move ${nav.monitor} down` }));
  assert.deepEqual(within(screen.getByRole("list", { name: nav.groups.observability })).getAllByRole("listitem").map((li) => li.getAttribute("aria-label")),
    [nav.scheduling, nav.monitor, nav.analytics, en.tasks.navigation]);
  assert.ok(screen.getByText(t.editor.unsaved));
  await user.click(saveButton());
  await waitFor(() => assert.equal(saves.length, 1));
  assert.deepEqual(saves[0], {
    revision: 0, landing: "", groups: [],
    items: [
      { id: "scheduling", label: { en: "", zh: "" }, position: 0 },
      { id: "monitor", label: { en: "", zh: "" }, position: 1 },
      { id: "analytics", label: { en: "", zh: "" }, position: 2 },
      { id: "task_center", label: { en: "", zh: "" }, position: 3 },
    ],
  });
  assert.ok(await screen.findByText(t.editor.saved));
  await waitFor(() => assert.ok(!screen.queryByText(t.editor.unsaved), "still unsaved"));
});

test("hiding an entry, renaming one and narrowing who sees one each send one change", async () => {
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("switch", { name: `Show ${nav.gpus}` }));
  await user.click(screen.getByRole("button", { name: `Rename ${nav.nodes}` }));
  await user.type(within(row(nav.nodes)).getByRole("textbox", { name: t.editor.nameEn }), "Machines");
  await user.click(within(row("Machines")).getByRole("button", { name: t.editor.renameDone }));
  const users = screen.getByRole("button", { name: `Users see ${nav.logs}` });
  assert.equal(users.getAttribute("aria-pressed"), "true");
  await user.click(users);
  assert.equal(screen.getByRole("button", { name: `Users see ${nav.logs}` }).getAttribute("aria-pressed"), "false");
  await user.click(saveButton());
  await waitFor(() => assert.equal(saves.length, 1));
  assert.deepEqual(saves[0].items, [
    { id: "nodes", label: { en: "Machines", zh: "" } },
    { id: "gpus", label: { en: "", zh: "" }, hidden: true },
    { id: "logs", label: { en: "", zh: "" }, roles: ["admin"] },
  ]);
});

test("Settings stays shown to administrators: its switch, its admin chip and its group's switch are locked", async () => {
  await open();
  assert.equal(screen.getByRole("switch", { name: `Show ${nav.settings}` }).getAttribute("aria-disabled") === "true"
    || (screen.getByRole("switch", { name: `Show ${nav.settings}` }) as HTMLElement).hasAttribute("data-disabled"), true);
  assert.equal((screen.getByRole("button", { name: `Admins see ${nav.settings}` }) as HTMLButtonElement).disabled, true);
  assert.equal((screen.getByRole("button", { name: `Users see ${nav.settings}` }) as HTMLButtonElement).disabled, false);
});

test("a custom entry with an address the server refuses shows the refusal at the address, then joins once fixed", async () => {
  consoleMenuApi.preview = async (body) => {
    previews++;
    const custom = body.items.find((item) => item.custom);
    if (custom?.target?.url && !custom.target.url.startsWith("https://")) {
      throw new APIError("MENU_TARGET_URL_INVALID", { id: custom.id, field: "target.url" }, en.common.apiError.MENU_TARGET_URL_INVALID, 400);
    }
    return { roles: [] };
  };
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("button", { name: t.editor.addItem }));
  const dialog = await screen.findByRole("dialog", { name: t.dialog.addItemTitle });
  await user.type(within(dialog).getByRole("textbox", { name: t.editor.nameEn }), "Team wiki");
  await user.type(within(dialog).getByRole("textbox", { name: t.dialog.url }), "javascript:alert(1)");
  await user.click(within(dialog).getByRole("radio", { name: t.icons.globe }));
  await user.click(within(dialog).getByRole("button", { name: t.dialog.add }));
  const alert = await within(dialog).findByRole("alert");
  assert.equal(alert.textContent, en.common.apiError.MENU_TARGET_URL_INVALID);
  assert.equal(within(dialog).getByRole("textbox", { name: t.dialog.url }).getAttribute("aria-invalid"), "true");
  await user.clear(within(dialog).getByRole("textbox", { name: t.dialog.url }));
  await user.type(within(dialog).getByRole("textbox", { name: t.dialog.url }), "https://wiki.example.com");
  await user.click(within(dialog).getByRole("button", { name: t.dialog.add }));
  // A failed check names no element: printing a DOM node blocks the loop.
  await waitFor(() => assert.ok(!document.querySelector("[role=dialog]"), "the dialog is still open"));
  assert.ok(row("Team wiki"));
  await user.click(saveButton());
  await waitFor(() => assert.equal(saves.length, 1));
  const custom = saves[0].items.find((item) => item.custom)!;
  assert.match(custom.id, /^custom\.[0-9a-f]{12}$/);
  assert.deepEqual({ ...custom, id: "x" }, {
    id: "x", custom: true, label: { en: "Team wiki", zh: "" }, icon: "globe", target: { kind: "external", url: "https://wiki.example.com" },
    group: "overview", position: 1,
  });
});

test("a save refused for one entry shows the refusal on that entry", async () => {
  consoleMenuApi.save = async () => { throw new APIError("MENU_ROLE_NOT_ALLOWED", { id: "logs", role: "user", field: "roles" }, "This entry cannot be shown to the role user.", 400); };
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("button", { name: `Users see ${nav.logs}` }));
  await user.click(saveButton());
  assert.equal((await within(row(nav.logs)).findByRole("alert")).textContent, "This entry cannot be shown to the role user.");
});

test("a save after another administrator's is refused; reloading replays these edits on their menu", async () => {
  let first = true;
  consoleMenuApi.save = async (body) => {
    saves.push(structuredClone(body));
    if (first) {
      first = false;
      // Bob hid the batches meanwhile.
      served = { ...defaultEditor(5), updated_by: "bob", updated_at: "2026-12-01T09:00:00Z" };
      served.groups.find((g) => g.id === "inference")!.items.find((i) => i.id === "batches")!.hidden = true;
      throw new APIError("MENU_REVISION_CONFLICT", { revision: 5 }, "conflict", 409);
    }
    served = defaultEditor(body.revision + 1);
    return structuredClone(served);
  };
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("switch", { name: `Show ${nav.gpus}` }));
  await user.click(saveButton());
  assert.ok(await screen.findByText(t.conflict.title));
  await user.click(screen.getByRole("button", { name: t.conflict.reapply }));
  await waitFor(() => assert.ok(!screen.queryByText(t.conflict.title), "the conflict is still shown"));
  assert.ok(screen.getByText(/bob/), "the other administrator's save is the base now");
  assert.equal(screen.getByRole("switch", { name: `Show ${nav.gpus}` }).getAttribute("aria-checked"), "false", "the edit is kept");
  await user.click(saveButton());
  await waitFor(() => assert.equal(saves.length, 2));
  assert.equal(saves[1].revision, 5);
  // Both stand: bob's hidden batches and this editor's hidden GPUs.
  assert.deepEqual(saves[1].items, [{ id: "gpus", label: { en: "", zh: "" }, hidden: true }, { id: "batches", label: { en: "", zh: "" }, hidden: true }]);
});

test("the conflict can also drop these edits", async () => {
  consoleMenuApi.save = async () => { served = defaultEditor(5); throw new APIError("MENU_REVISION_CONFLICT", { revision: 5 }, "conflict", 409); };
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("switch", { name: `Show ${nav.gpus}` }));
  await user.click(saveButton());
  await user.click(await screen.findByRole("button", { name: t.conflict.discard }));
  await waitFor(() => assert.ok(!document.querySelector("[role=alert]"), "the conflict is still shown"));
  assert.equal(screen.getByRole("switch", { name: `Show ${nav.gpus}` }).getAttribute("aria-checked"), "true");
  assert.equal((saveButton() as HTMLButtonElement).disabled, true);
});

test("reset to default asks first, then resets the revision the editor read", async () => {
  served = { ...defaultEditor(7), updated_by: "admin", updated_at: "2026-12-01T08:00:00Z" };
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("button", { name: t.editor.resetAll }));
  const confirm = await screen.findByRole("dialog", { name: t.editor.resetAllTitle });
  await user.click(within(confirm).getByRole("button", { name: t.editor.resetAll }));
  await waitFor(() => assert.deepEqual(resets, [7]));
  assert.ok(await screen.findByText(t.editor.resetDone));
});

test("discard returns to the saved menu; a link elsewhere asks before leaving unsaved edits", async () => {
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("switch", { name: `Show ${nav.gpus}` }));
  await user.click(screen.getByRole("link", { name: "Elsewhere" }));
  const guard = await screen.findByRole("dialog", { name: t.guard.title });
  await user.click(within(guard).getByRole("button", { name: en.common.actions.cancel }));
  // A failed check names no element: printing a DOM node blocks the loop.
  await waitFor(() => assert.ok(!document.querySelector("[role=dialog]"), "the dialog is still open"));
  await user.click(screen.getByRole("button", { name: t.editor.discard }));
  assert.equal(screen.getByRole("switch", { name: `Show ${nav.gpus}` }).getAttribute("aria-checked"), "true");
  assert.ok(!screen.queryByText(t.editor.unsaved), "still unsaved");
});

test("a custom group is added through its dialog, can be emptied and deleted", async () => {
  const user = userEvent.setup();
  await open();
  await user.click(screen.getByRole("button", { name: t.editor.addGroup }));
  const dialog = await screen.findByRole("dialog", { name: t.dialog.addGroupTitle });
  await user.type(within(dialog).getByRole("textbox", { name: t.editor.nameZh }), "常用");
  await user.click(within(dialog).getByRole("button", { name: t.dialog.add }));
  const group = await screen.findByRole("list", { name: "常用" });
  assert.ok(within(group).getByText(t.editor.emptyGroup));
  await user.click(screen.getByRole("button", { name: `Move group 常用 up` }));
  await user.click(screen.getByRole("button", { name: `Delete group 常用` }));
  assert.ok(!screen.queryByRole("list", { name: "常用" }), "the group is still there");
  assert.ok(previews >= 1, "the dialog asked the server before adding");
});

test("the preview shows each role's menu as the server resolves the edits, and says when it cannot", async () => {
  const userMenu = manifestWithMenu().menu;
  userMenu.groups = userMenu.groups.map((group) => ({ ...group, items: group.items.filter((item) => item.id !== "logs") }));
  let refuse = false;
  consoleMenuApi.preview = async () => {
    previews++;
    if (refuse) throw new APIError("MENU_SETTINGS_REQUIRED", { id: "settings" }, en.common.apiError.MENU_SETTINGS_REQUIRED, 400);
    return { roles: [{ role: "admin", menu: manifestWithMenu().menu }, { role: "user", menu: userMenu }] };
  };
  const user = userEvent.setup();
  await open();
  const admins = await screen.findByRole("navigation", { name: "Menu for Admins" });
  assert.ok(within(admins).getByText(nav.logs));
  await user.click(screen.getByRole("tab", { name: t.roles.user }));
  const users = await screen.findByRole("navigation", { name: "Menu for Users" });
  assert.ok(!within(users).queryByText(nav.logs), "users do not see the logs");
  assert.ok(within(users).getByText("Start page: /dashboard"));
  refuse = true;
  await user.click(screen.getByRole("switch", { name: `Show ${nav.gpus}` }));
  assert.ok(await screen.findByText(t.preview.unavailable));
  assert.ok(await screen.findByText(en.common.apiError.MENU_SETTINGS_REQUIRED));
});

test("dragging an entry onto another places it before that one, and onto a group heading moves it to that group's end", async () => {
  await open();
  const dataTransfer = { setData() {}, getData: () => "", effectAllowed: "", dropEffect: "" };
  const handle = (name: string) => row(name).querySelector("[draggable=true]") as HTMLElement;
  fireEvent.dragStart(handle(nav.networks), { dataTransfer });
  fireEvent.dragOver(row(nav.platforms), { dataTransfer });
  fireEvent.drop(row(nav.platforms), { dataTransfer });
  fireEvent.dragEnd(handle(nav.networks), { dataTransfer });
  const order = () => within(screen.getByRole("list", { name: nav.groups.compute })).getAllByRole("listitem").map((li) => li.getAttribute("aria-label"));
  assert.deepEqual(order(), [nav.networks, nav.platforms, nav.nodes, nav.gpus, nav.storage]);
  const admin = screen.getByRole("list", { name: nav.groups.admin }).parentElement as HTMLElement;
  fireEvent.dragStart(handle(nav.gpus), { dataTransfer });
  fireEvent.dragOver(admin, { dataTransfer });
  fireEvent.drop(admin, { dataTransfer });
  assert.deepEqual(within(screen.getByRole("list", { name: nav.groups.admin })).getAllByRole("listitem").map((li) => li.getAttribute("aria-label")),
    [nav.apiKeys, nav.logs, nav.settings, en.tenants.menu, nav.gpus]);
  assert.ok(screen.getByText(t.editor.unsaved));
});
