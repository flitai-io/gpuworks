// The side menu (ui/src/app/AppSidebar.tsx) and the landing redirect
// (ui/src/app/menu/LandingRedirect.tsx) as the server's menu drives them,
// mounted through the whole console frame (ui/src/App.tsx) behind a
// signed-in session. The server is a fetch stub; the manifest's menu is the
// default one (tests/fixtures/consoleMenuDefault.json) changed per case the
// way an administrator's customization changes it.
import assert from "node:assert/strict";
import fs from "node:fs";
import { register } from "node:module";
import { pathToFileURL } from "node:url";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { dom, createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

register(pathToFileURL(new URL("./deploySleepableCssHook.mjs", import.meta.url).pathname));
const closeChannels = trackMessageChannels();
for (const name of ["KeyboardEvent", "PointerEvent", "MouseEvent", "FocusEvent", "Document", "HTMLAnchorElement", "HTMLDivElement", "HTMLSpanElement", "HTMLImageElement", "DocumentFragment", "Text", "Event", "CustomEvent", "AbortController", "AbortSignal"] as const) {
  if (dom.window[name]) Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
if (!("getAnimations" in dom.window.Element.prototype)) {
  Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
}
class SilentEventSource { readyState = 0; addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: SilentEventSource, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
Object.defineProperty(globalThis, "sessionStorage", { value: dom.window.sessionStorage, configurable: true });

const namespaces = fs.readdirSync(new URL("../src/i18n/locales/en/", import.meta.url)).map((file) => file.replace(/\.json$/, ""));
const { i18n, locale } = await createI18n(["common", ...namespaces.filter((ns) => ns !== "common")]);
const common = locale.common;
const menuText = locale.menu;
const { i18n: zhI18n, locale: zhLocale } = await createI18n(["common", ...namespaces.filter((ns) => ns !== "common")], "zh");

const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter, useLocation } = await import("react-router-dom");
const { ConfigProvider } = await import("antd");
const { default: App } = await import("../src/App.tsx");
const { resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
const { resetBrandingForTest } = await import("../src/branding.tsx");
const { resetAnimationFrameScheduler } = await import("@base-ui/utils/useAnimationFrame");
const { consoleMenu, manifestWithMenu } = await import("./helpers/consoleMenu.ts");
type ConsoleMenu = import("../src/consoleManifest.ts").ConsoleMenu;

const originalFetch = globalThis.fetch;
let manifestAnswer: () => Response | Promise<Response> = () => Response.json(manifestWithMenu());
let manifestReads = 0;
function serve() {
  const routes: Record<string, () => Response | Promise<Response>> = {
    "/api/v1/auth/me": () => Response.json({ id: 1, username: "ops", role: "user" }),
    "/api/v1/branding": () => Response.json({ product_name: "", console_title: "", login_description: "", logo: "" }),
    "/api/v1/notices": () => Response.json({ notices: [], unread: 0 }),
    "/api/v1/updates": () => Response.json({ code: "UPDATE_CHECK_FAILED", message: "channel unreachable" }, { status: 502 }),
    "/api/v1/console/manifest": () => { manifestReads++; return manifestAnswer(); },
  };
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const path = new URL(String(input instanceof Request ? input.url : input), "http://localhost/").pathname;
    const route = routes[path];
    if (route) return route();
    return Response.json({ code: "NOT_FOUND", message: `no stub for ${path}` }, { status: 404 });
  }) as typeof fetch;
}

beforeEach(() => {
  localStorage.clear();
  resetBrandingForTest();
  resetConsoleManifestForTest();
  manifestReads = 0;
  manifestAnswer = () => Response.json(manifestWithMenu());
  serve();
});
afterEach(async () => {
  cleanup();
  resetAnimationFrameScheduler();
  globalThis.fetch = originalFetch;
});
after(() => closeChannels());

let at = "";
function Where() {
  at = useLocation().pathname;
  return null;
}
let navLabel = common.header.navigation;
async function mountApp(path: string, instance = i18n) {
  navLabel = instance.t("common:header.navigation");
  render(
    <I18nextProvider i18n={instance}>
      <ConfigProvider theme={{ token: { motion: false } }}>
        <MemoryRouter initialEntries={[path]}><App /><Where /></MemoryRouter>
      </ConfigProvider>
    </I18nextProvider>,
  );
  await screen.findByRole("complementary", { name: navLabel });
}
const sideMenu = () => screen.getByRole("complementary", { name: navLabel });
const structure = () => within(sideMenu()).queryAllByRole("region").map((region) => [
  region.getAttribute("aria-label"),
  within(region).getAllByRole("link").map((link) => link.textContent),
]);

// An administrator's customization as the server resolves it for this
// viewer: a renamed, reordered group, a hidden entry, a custom group with an
// external and an internal entry, and a locked entry.
function customized(): ConsoleMenu {
  const menu = consoleMenu();
  const compute = menu.groups.find((group) => group.id === "compute")!;
  compute.label = { en: "Hardware", zh: "硬件" };
  compute.items = compute.items.filter((item) => item.id !== "gpus").reverse();
  menu.groups = menu.groups.filter((group) => group.id !== "models");
  menu.groups.unshift({
    id: "custom.mine01",
    label: { en: "Favourites", zh: "" },
    items: [
      { id: "custom.wiki01", source: "custom", label: { en: "Team wiki", zh: "团队知识库" }, icon: "link", target: { kind: "external", url: "https://wiki.example.com/gpu" } },
      { id: "custom.off001", source: "custom", label: { en: "", zh: "离线节点" }, icon: "nodes", target: { kind: "internal", path: "/nodes?status=offline" }, locked: true },
    ],
  });
  menu.landing = "/deployments";
  return menu;
}

test("the menu is exactly the server's: its order, names, groups and nothing else", async () => {
  manifestAnswer = () => Response.json(manifestWithMenu(customized()));
  await mountApp("/apikeys");
  await within(sideMenu()).findByRole("link", { name: /Team wiki/ });
  assert.deepEqual(structure(), [
    ["Favourites", ["Team wiki", "离线节点"]],
    [common.navigation.dashboard, [common.navigation.dashboard]],
    [common.navigation.groups.observability, [common.navigation.monitor, common.navigation.scheduling, common.navigation.analytics, locale.tasks.navigation]],
    ["Hardware", [common.navigation.networks, common.navigation.storage, common.navigation.nodes, common.navigation.platforms]],
    [common.navigation.groups.inference, [common.navigation.deployments, common.navigation.batches, common.navigation.playground, common.navigation.evaluations]],
    [locale.apps.navigation, [locale.apps.nav.catalog, locale.apps.nav.instances]],
    [common.navigation.groups.admin, [common.navigation.apiKeys, common.navigation.logs, common.navigation.settings, locale.tenants.menu]],
  ]);
  assert.equal(within(sideMenu()).queryByRole("link", { name: common.navigation.gpus }), null, "a hidden entry is not rendered");
  assert.equal(within(sideMenu()).queryByRole("region", { name: common.navigation.groups.models }), null);
  assert.equal(manifestReads, 1);
});

test("an external entry opens a new tab without handing over the console, and says so", async () => {
  manifestAnswer = () => Response.json(manifestWithMenu(customized()));
  await mountApp("/apikeys");
  const wiki = await within(sideMenu()).findByRole("link", { name: /Team wiki/ });
  assert.equal(wiki.getAttribute("href"), "https://wiki.example.com/gpu");
  assert.equal(wiki.getAttribute("target"), "_blank");
  assert.equal(wiki.getAttribute("rel"), "noopener noreferrer");
  assert.ok(within(wiki).getByRole("img", { name: menuText.sidebar.newTab }));
  const offline = within(sideMenu()).getByRole("link", { name: /离线节点/ });
  assert.equal(offline.getAttribute("href"), "/nodes?status=offline");
  assert.equal(offline.getAttribute("target"), null);
  assert.ok(within(offline).getByRole("img", { name: common.consoleExtension.locked.badge }), "a locked entry is marked");
});

test("names follow the language: the administrator's name where given, the default name otherwise", async () => {
  manifestAnswer = () => Response.json(manifestWithMenu(customized()));
  await mountApp("/apikeys", zhI18n);
  await within(sideMenu()).findByRole("link", { name: /团队知识库/ });
  assert.ok(within(sideMenu()).getByRole("region", { name: "硬件" }));
  // A group named in English only keeps that name in Chinese.
  assert.ok(within(sideMenu()).getByRole("region", { name: "Favourites" }));
  assert.ok(within(sideMenu()).getByRole("link", { name: zhLocale.common.navigation.nodes }));
});

test("the current page's entry is marked, and following an entry moves the mark", async () => {
  const user = userEvent.setup();
  await mountApp("/nodes/does-not-exist");
  const nodes = await within(sideMenu()).findByRole("link", { name: common.navigation.nodes });
  assert.equal(nodes.getAttribute("aria-current"), "page");
  await user.click(within(sideMenu()).getByRole("link", { name: common.navigation.logs }));
  await waitFor(() => assert.equal(within(sideMenu()).getByRole("link", { name: common.navigation.logs }).getAttribute("aria-current"), "page"));
  assert.equal(at, "/logs");
});

test("\"/\" opens the landing page the server chose, after the menu answers", async () => {
  let release: () => void = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  manifestAnswer = async () => { await held; return Response.json(manifestWithMenu(customized())); };
  await mountApp("/");
  await screen.findByRole("complementary", { name: common.header.navigation });
  assert.equal(at, "/", "nothing opens before the server said where");
  assert.equal(within(sideMenu()).queryAllByRole("link").length, 0, "no default menu paints while the server is asked");
  release();
  await waitFor(() => assert.equal(at, "/deployments"));
});

test("a reload paints the menu this user saw last at once, then the server's answer", async () => {
  await mountApp("/apikeys");
  await within(sideMenu()).findByRole("link", { name: common.navigation.nodes });
  cleanup();
  resetConsoleManifestForTest();
  let release: () => void = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  manifestAnswer = async () => { await held; return Response.json(manifestWithMenu(customized())); };
  await mountApp("/apikeys");
  // The remembered (default) menu, before the manifest answers.
  assert.ok(await within(sideMenu()).findByRole("link", { name: common.navigation.gpus }));
  release();
  await within(sideMenu()).findByRole("link", { name: /Team wiki/ });
  assert.equal(within(sideMenu()).queryByRole("link", { name: common.navigation.gpus }), null);
});

test("a menu that cannot be read says so and can be asked again", async () => {
  manifestAnswer = () => Response.json({ code: "INTERNAL_ERROR", message: "db down" }, { status: 500 });
  const user = userEvent.setup();
  await mountApp("/apikeys");
  assert.ok(await within(sideMenu()).findByText(menuText.sidebar.unavailable));
  assert.equal(within(sideMenu()).queryAllByRole("link").length, 0);
  manifestAnswer = () => Response.json(manifestWithMenu());
  await user.click(within(sideMenu()).getByRole("button", { name: menuText.sidebar.retry }));
  assert.ok(await within(sideMenu()).findByRole("link", { name: common.navigation.nodes }));
  assert.equal(within(sideMenu()).queryByText(menuText.sidebar.unavailable), null);
});

test("\"/\" falls back to the dashboard when the menu cannot be read", async () => {
  manifestAnswer = () => Response.json({ code: "INTERNAL_ERROR", message: "db down" }, { status: 500 });
  await mountApp("/");
  await waitFor(() => assert.equal(at, "/dashboard"));
});
