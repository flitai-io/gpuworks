import assert from "node:assert/strict";
import test from "node:test";

import { navItemForPath, sectionGroup, selectedNavKey } from "../src/navigation.tsx";
import { cachedMenu, menuLabel, navGroupsFromMenu, rememberMenu } from "../src/app/menu/consoleMenu.ts";
import { MENU_ICONS, menuIcon } from "../src/app/menu/menuIcons.ts";
import { ConsoleIcon } from "../src/ui-kit/consoleIcons.ts";
import { consoleMenu } from "./helpers/consoleMenu.ts";

// The menu is the server's (internal/server/menu); these cases read the
// default one it sends (tests/fixtures/consoleMenuDefault.json) through the
// console's own conversion, the way the side menu and the breadcrumb do.
const navGroups = navGroupsFromMenu(consoleMenu());
const keysIn = (labelKey: string) => navGroups.find((group) => group.labelKey === labelKey)?.items.map((item) => item.key);

// Monitoring and analysis lead, then resources, then serving, then
// administration; new features go to the end of a group, so this order is
// the contract the menu keeps.
test("the overview sits above the groups, which run from monitoring through resources and serving down to administration", () => {
  assert.equal(navGroups[0].labelKey, undefined);
  assert.deepEqual(navGroups[0].items.map((item) => item.key), ["/dashboard"]);
  assert.deepEqual(navGroups.slice(1).map((group) => group.labelKey), [
    "navigation.groups.observability",
    "navigation.groups.compute",
    "navigation.groups.models",
    "navigation.groups.inference",
    "apps:navigation",
    "navigation.groups.admin",
  ]);
  assert.deepEqual(keysIn("navigation.groups.inference"), ["/deployments", "/batches", "/playground/chat", "/evaluations"]);
  assert.deepEqual(keysIn("apps:navigation"), ["/apps/catalog", "/apps/instances"]);
  assert.deepEqual(keysIn("navigation.groups.models"), ["/models", "/inference-templates", "/images"]);
  // Kubernetes clusters are listed with the external platforms: no entry of their own.
  assert.deepEqual(keysIn("navigation.groups.compute"), ["/providers", "/nodes", "/gpus", "/storage", "/networks"]);
  assert.deepEqual(keysIn("navigation.groups.observability"), ["/monitor", "/scheduling", "/analytics", "/tasks"]);
  assert.deepEqual(keysIn("navigation.groups.admin"), ["/apikeys", "/logs", "/settings", "/tenants"]);
});

// The group leads the menu, so it is capped: further views become tabs.
test("monitoring and analysis holds at most five entries", () => {
  assert.ok((keysIn("navigation.groups.observability") ?? []).length <= 5);
});

test("every entry is listed once", () => {
  const keys = navGroups.flatMap((group) => group.items.map((item) => item.key));
  assert.equal(new Set(keys).size, keys.length);
});

// Folded, only the icons show, so two default entries must never share one.
test("no two entries share an icon", () => {
  const icons = navGroups.flatMap((group) => group.items.map((item) => (item.icon as { type: unknown }).type));
  assert.equal(new Set(icons).size, icons.length);
});

// Deploying is the inference services list's create action, not a menu entry.
test("the deploy page has no entry of its own: it highlights inference services under that group", () => {
  assert.equal(navGroups.some((group) => group.items.some((item) => item.key === "/deploy")), false);
  assert.equal(selectedNavKey("/deploy", navGroups), "/deployments");
  assert.equal(navItemForPath("/deploy", navGroups)?.item.labelKey, "navigation.deployments");
  // Its breadcrumb names the group, then links back to the list (DeployPage's parents).
  assert.equal(sectionGroup("/deploy", navGroups)?.labelKey, "navigation.groups.inference");
});

test("the overview shows no section crumb; every other page names its group", () => {
  assert.equal(sectionGroup("/deployments", navGroups)?.labelKey, "navigation.groups.inference");
  assert.equal(sectionGroup("/dashboard", navGroups), undefined);
  assert.equal(sectionGroup("/batches", navGroups)?.labelKey, "navigation.groups.inference");
  assert.equal(sectionGroup("/scheduling", navGroups)?.labelKey, "navigation.groups.observability");
  assert.equal(sectionGroup("/logs", navGroups)?.labelKey, "navigation.groups.admin");
  assert.equal(sectionGroup("/providers", navGroups)?.labelKey, "navigation.groups.compute");
});

test("a nested route selects the menu item key; an unknown one falls back to its first segment", () => {
  assert.equal(selectedNavKey("/playground/audio", navGroups), "/playground/chat");
  assert.equal(selectedNavKey("/nodes?status=offline", navGroups), "/nodes");
  assert.equal(selectedNavKey("/", navGroups), "/dashboard");
  assert.equal(selectedNavKey("/nowhere/x", navGroups), "/nowhere");
});

test("an administrator's custom entries convert as sent: external ones never match a path, a renamed group names the section", () => {
  const menu = consoleMenu();
  menu.groups[1].label = { en: "Watch", zh: "" };
  menu.groups[1].items.push(
    { id: "custom.wiki01", source: "custom", label: { en: "Wiki", zh: "知识库" }, icon: "link", target: { kind: "external", url: "https://wiki.example.com/monitor" } },
    { id: "custom.off001", source: "custom", label: { en: "", zh: "离线节点" }, icon: "unknown-icon", target: { kind: "internal", path: "/nodes?status=offline" }, locked: true },
  );
  const groups = navGroupsFromMenu(menu);
  const [wiki, offline] = groups[1].items.slice(-2);
  assert.deepEqual({ key: wiki.key, external: wiki.external, id: wiki.id }, { key: "https://wiki.example.com/monitor", external: true, id: "custom.wiki01" });
  assert.equal(offline.key, "/nodes?status=offline");
  assert.equal(offline.locked, true);
  assert.equal((offline.icon as { type: unknown }).type, ConsoleIcon.manifest, "an unknown icon draws the document icon");
  assert.equal(navItemForPath("/monitor", groups)?.item.key, "/monitor");
  // The custom shortcut sits above the built-in nodes entry, so it files /nodes.
  assert.equal(navItemForPath("/nodes", groups)?.item.id, "custom.off001", "the first entry in menu order for a section is the one highlighted");
  assert.equal(sectionGroup("/scheduling", groups)?.label?.en, "Watch");
  assert.deepEqual(navGroupsFromMenu(undefined), []);
});

test("a name follows the viewer's language, falls back to the default name, and a custom one to the other language", () => {
  const t = (key: string) => `t(${key})`;
  assert.equal(menuLabel(t, "en", { labelKey: "navigation.nodes" }), "t(navigation.nodes)");
  assert.equal(menuLabel(t, "zh", { labelKey: "navigation.nodes", label: { en: "Machines", zh: "" } }), "t(navigation.nodes)");
  assert.equal(menuLabel(t, "en", { labelKey: "navigation.nodes", label: { en: "Machines", zh: "" } }), "Machines");
  assert.equal(menuLabel(t, "zh-CN", { label: { en: "", zh: "知识库" } }), "知识库");
  assert.equal(menuLabel(t, "en", { label: { en: "", zh: "知识库" } }), "知识库");
  assert.equal(menuLabel(t, "en", {}), "");
});

test("the last menu is remembered per user and a broken or missing copy reads as none", () => {
  const store = new Map<string, string>();
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => { store.set(k, v); }, removeItem: (k: string) => { store.delete(k); } },
  });
  const menu = consoleMenu();
  rememberMenu("alice", menu);
  assert.deepEqual(cachedMenu("alice"), menu);
  assert.equal(cachedMenu("bob"), undefined);
  assert.equal(cachedMenu(undefined), undefined);
  rememberMenu(undefined, menu);
  store.set("gpuworks.consoleMenu.carol", "{not json");
  assert.equal(cachedMenu("carol"), undefined);
  store.set("gpuworks.consoleMenu.dave", JSON.stringify({ revision: 1 }));
  assert.equal(cachedMenu("dave"), undefined);
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: { getItem: () => { throw new Error("blocked"); }, setItem: () => { throw new Error("full"); } },
  });
  assert.equal(cachedMenu("alice"), undefined);
  assert.doesNotThrow(() => rememberMenu("alice", menu));
});

test("every icon name the server can send draws an icon", () => {
  for (const name of Object.keys(MENU_ICONS)) assert.equal(menuIcon(name), MENU_ICONS[name]);
  assert.equal(menuIcon(undefined), ConsoleIcon.manifest);
});

// Apps have a group of their own: the app center and the instances. An
// instance's page, the open resolver and the older /apps address file under
// the instances; a job run's page files under the task center.
test("app pages file under their two entries, a job run's page under the task center", () => {
  assert.equal(selectedNavKey("/apps/catalog", navGroups), "/apps/catalog");
  assert.equal(selectedNavKey("/apps/instances", navGroups), "/apps/instances");
  assert.equal(selectedNavKey("/apps/instances/inst-1", navGroups), "/apps/instances");
  assert.equal(selectedNavKey("/apps/open/hello/home", navGroups), "/apps/instances");
  assert.equal(selectedNavKey("/apps", navGroups), "/apps/instances");
  assert.equal(sectionGroup("/apps/catalog", navGroups)?.labelKey, "apps:navigation");
  assert.equal(selectedNavKey("/tasks/job-runs/jobrun-1", navGroups), "/tasks");
  assert.equal(sectionGroup("/tasks", navGroups)?.labelKey, "navigation.groups.observability");
});
