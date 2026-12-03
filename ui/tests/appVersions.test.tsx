import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, list } from "./helpers/appFixtures.ts";
import { fetchServer, ok, type Reply, type Seen } from "./helpers/appFetch.ts";

// App versions, available apps and repositories in the app center, over the
// wire: the catalog card shows the version and the update the server says is
// available; Upgrade opens the preview of that version (from → to, its
// changelog, the grants), and Install sends it with the ticked grants. The
// available apps list what the server decided (install, upgrade, none) and
// the repositories' failures. The versions dialog lists the kept versions
// and switches with a confirmation, forced where the server marks the
// downgrade refused. The repositories dialog checks for updates, adds a
// repository and uploads a bundle.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within } = rtl;

let restore = () => {};
afterEach(() => { message.destroy(); cleanup(); restore(); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const result = (overrides = {}) => ({ app: catalogEntry({ version: "0.3.0" }), created: false, recreated: 0, recreated_instances: [], notice: null, restart_instances: [], ...overrides });

const hello = catalogEntry({
  name: "hello", title: { en: "Hello", zh: "你好" }, version: "0.2.0", origin: "index", repository: "lab", versions_kept: 2,
  update_available: { version: "0.3.0", repository: "lab" },
  capabilities: [{ name: "gateway", risky: true, granted: false }],
});

const preview = (overrides = {}) => ({
  valid: true, problems: [],
  app: { name: "hello", title: { en: "Hello", zh: "你好" }, description: { en: "", zh: "" }, version: "0.3.0", requires: "", changelog: { en: "Adds a gateway.", zh: "加上网关。" } },
  capabilities: [{ name: "gateway", risky: true, granted: false }],
  changes: { new: false, unchanged: false, version: { from: "0.2.0", to: "0.3.0", kind: "upgrade", refused: false }, capabilities_added: ["gateway"], instances: [] },
  ...overrides,
});

function serve(routes: Record<string, (seen: Seen) => Reply>, entries = [hello]) {
  const server = fetchServer({
    "GET /api/v1/app-catalog": () => ok(list(entries)),
    "GET /api/v1/app-instances": () => ok(list([])),
    ...routes,
  });
  restore = server.restore;
  return server;
}

test("the card shows the version and the update; Upgrade previews from → to with the changelog and installs with the ticked grant", async () => {
  const server = serve({
    "POST /api/v1/app-catalog/preview": () => ok(preview()),
    "POST /api/v1/app-catalog/install": () => ok(result()),
  });
  const user = mount();
  const card = await screen.findByRole("article", { name: "Hello" });
  assert.ok(within(card).getByText(fill(a.versions.short, { version: "0.2.0" })));
  assert.ok(within(card).getByText(fill(a.versions.updateAvailable, { version: "0.3.0" })));
  await user.click(within(card).getByRole("button", { name: fill(a.available.upgrade, { version: "0.3.0" }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.available.installTitle, { app: "hello" }) });
  assert.ok(await within(dialog).findByText(fill(a.versions.fromTo, { from: "0.2.0", to: "0.3.0" })));
  assert.ok(within(dialog).getByText("Adds a gateway."));
  assert.ok(within(dialog).getByText(a.versions.kind.upgrade));
  await user.click(within(dialog).getByRole("checkbox", { name: a.capability.gateway.name }));
  await user.click(within(dialog).getByRole("button", { name: a.available.confirm }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(a.available.installTitle, { app: "hello" }) }), null));
  const previewSent = server.seen.find((entry) => entry.method === "POST" && entry.path === "/api/v1/app-catalog/preview");
  assert.deepEqual(previewSent?.body, { repository: "lab", app: "hello", version: "0.3.0" });
  const install = server.seen.find((entry) => entry.method === "POST" && entry.path === "/api/v1/app-catalog/install");
  assert.deepEqual(install?.body, { repository: "lab", app: "hello", version: "0.3.0", grants: ["gateway"], force: false });
  assert.deepEqual(server.unexpected, []);
});

test("a downgrade the installed version refuses needs the force box before Install is enabled", async () => {
  const server = serve({
    "POST /api/v1/app-catalog/preview": () => ok(preview({
      capabilities: [],
      changes: { new: false, unchanged: false, version: { from: "2.0.0", to: "1.0.0", kind: "downgrade", refused: true }, capabilities_added: [], instances: [] },
    })),
    "POST /api/v1/app-catalog/install": () => ok(result()),
  });
  const user = mount();
  const card = await screen.findByRole("article", { name: "Hello" });
  await user.click(within(card).getByRole("button", { name: fill(a.available.upgrade, { version: "0.3.0" }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.available.installTitle, { app: "hello" }) });
  assert.ok(await within(dialog).findByText(a.versions.refusedTitle));
  const install = within(dialog).getByRole("button", { name: a.available.confirm });
  assert.equal((install as HTMLButtonElement).disabled, true);
  await user.click(within(dialog).getByRole("checkbox", { name: a.versions.force }));
  assert.equal((install as HTMLButtonElement).disabled, false);
  await user.click(install);
  await waitFor(() => assert.ok(server.seen.some((entry) => entry.path === "/api/v1/app-catalog/install")));
  const sent = server.seen.find((entry) => entry.path === "/api/v1/app-catalog/install");
  assert.equal((sent?.body as { force: boolean }).force, true);
});

test("the available apps list the server's action per app and name an unreadable repository; a failed load says so", async () => {
  const version = (v: string, installable = true) => ({ version: v, requires: "", installable, reason: installable ? null : { code: "APP_NEEDS_NEWER_PLATFORM", params: { app: "notes", version: v, requires: ">=27.1", platform: "v26.12.0" }, message: "m" },
    capabilities: [], changelog: { en: "", zh: "" }, released_at: "2026-12-01T00:00:00Z", images: [] });
  serve({
    "GET /api/v1/app-catalog/available": () => ok({
      items: [
        { repository: "official", name: "hello", title: { en: "Hello", zh: "你好" }, description: { en: "", zh: "" }, installed: { version: "0.2.0", source: "imported", origin: "index", repository: "lab" }, versions: [version("0.3.0")], action: "upgrade", target: "0.3.0" },
        { repository: "lab", name: "notes", title: { en: "Notes", zh: "笔记" }, description: { en: "", zh: "" }, installed: null, versions: [version("2.0.0", false)], action: "none", target: "" },
        { repository: "builtin", name: "acceptance", title: { en: "Acceptance", zh: "验收" }, description: { en: "", zh: "" }, installed: null, versions: [version("0.3.0")], action: "install", target: "0.3.0" },
      ],
      errors: [{ repository: "broken", code: "APP_REPOSITORY_NOT_CACHED", params: { repository: "broken" }, message: "m" }],
    }),
  });
  const user = mount();
  await user.click(await screen.findByRole("button", { name: a.available.open }));
  const dialog = await screen.findByRole("dialog", { name: a.available.title });
  const helloRow = await within(dialog).findByRole("listitem", { name: "Hello" });
  assert.ok(within(helloRow).getByRole("button", { name: fill(a.available.upgrade, { version: "0.3.0" }) }));
  const notes = within(dialog).getByRole("listitem", { name: "Notes" });
  assert.equal(within(notes).queryByRole("button"), null);
  assert.ok(within(notes).getByText(a.available.noneInstallable, { exact: false }));
  assert.ok(within(notes).getByText(fill(c.apiError.APP_NEEDS_NEWER_PLATFORM, { app: "notes", version: "2.0.0", requires: ">=27.1", platform: "v26.12.0" })));
  assert.ok(within(within(dialog).getByRole("listitem", { name: "Acceptance" })).getByRole("button", { name: a.available.install }));
  assert.ok(within(dialog).getByText(fill(a.available.repositoryUnreadable, { repository: "broken" })));
});

test("an embedded app the server does not preinstall is offered from builtin; Install previews and installs it from there", async () => {
  const finetune = { repository: "builtin", name: "finetune", title: { en: "Fine-tuning", zh: "微调" }, description: { en: "", zh: "" }, installed: null,
    versions: [{ version: "0.1.0", requires: ">=26.12", installable: true, reason: null, capabilities: [], changelog: { en: "", zh: "" }, released_at: "2026-12-02T00:00:00Z", images: [] }],
    action: "install", target: "0.1.0" };
  const server = serve({
    "GET /api/v1/app-catalog/available": () => ok({ items: [finetune], errors: [] }),
    "POST /api/v1/app-catalog/preview": () => ok(preview({
      app: { name: "finetune", title: { en: "Fine-tuning", zh: "微调" }, description: { en: "", zh: "" }, version: "0.1.0", requires: ">=26.12", changelog: { en: "", zh: "" } },
      capabilities: [],
      changes: { new: true, unchanged: false, version: null, capabilities_added: [], instances: [] },
    })),
    "POST /api/v1/app-catalog/install": () => ok(result({ app: catalogEntry({ name: "finetune", version: "0.1.0", source: "builtin", origin: "builtin" }), created: true })),
  }, []);
  const user = mount();
  await user.click(await screen.findByRole("button", { name: a.available.open }));
  const dialog = await screen.findByRole("dialog", { name: a.available.title });
  const row = await within(dialog).findByRole("listitem", { name: "Fine-tuning" });
  assert.ok(within(row).getByText(fill(a.available.from, { repository: "builtin" })));
  assert.equal(within(row).queryByText(fill(a.available.installed, { version: "0.1.0" }), { exact: false }), null);
  await user.click(within(row).getByRole("button", { name: a.available.install }));
  const install = await screen.findByRole("dialog", { name: fill(a.available.installTitle, { app: "finetune" }) });
  await user.click(await within(install).findByRole("button", { name: a.available.confirm }));
  await waitFor(() => assert.ok(server.seen.some((entry) => entry.method === "POST" && entry.path === "/api/v1/app-catalog/install")));
  const previewSent = server.seen.find((entry) => entry.method === "POST" && entry.path === "/api/v1/app-catalog/preview");
  assert.deepEqual(previewSent?.body, { repository: "builtin", app: "finetune", version: "0.1.0" });
  const sent = server.seen.find((entry) => entry.method === "POST" && entry.path === "/api/v1/app-catalog/install");
  assert.deepEqual(sent?.body, { repository: "builtin", app: "finetune", version: "0.1.0", grants: [], force: false });
  assert.deepEqual(server.unexpected, []);
});

test("a failed load of the available apps is shown", async () => {
  serve({ "GET /api/v1/app-catalog/available": () => ({ status: 502, body: { code: "INTERNAL_ERROR", error: "down" } }) });
  const user = mount();
  await user.click(await screen.findByRole("button", { name: a.available.open }));
  const dialog = await screen.findByRole("dialog", { name: a.available.title });
  assert.ok(await within(dialog).findByText(a.available.loadFailed));
});

test("the versions dialog lists the kept versions and switches with a confirmation, forced where the downgrade is refused", async () => {
  const server = serve({
    "GET /api/v1/app-catalog/hello/versions": () => ok(list([
      { id: 9, version: "0.2.0", digest: "d", origin: "index", repository: "lab", installed_at: "2026-12-01T00:00:00Z", current: true, instances: 2, kind: "same", downgrade_refused: false },
      { id: 4, version: "0.1.0", digest: "e", origin: "import", repository: "", installed_at: "2026-11-30T00:00:00Z", current: false, instances: 0, kind: "downgrade", downgrade_refused: true },
    ])),
    "POST /api/v1/app-catalog/hello/rollback": () => ok(result()),
  });
  const user = mount("/apps/catalog?detail=hello");
  const drawer = await screen.findByRole("dialog", { name: "Hello" });
  await user.click(within(drawer).getByRole("button", { name: fill(a.versions.open_other, { count: 2 }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.versions.dialogTitle, { app: "Hello" }) });
  const current = await within(dialog).findByRole("listitem", { name: "0.2.0" });
  assert.ok(within(current).getByText(a.versions.current));
  assert.equal(within(current).queryByRole("button"), null);
  const older = within(dialog).getByRole("listitem", { name: "0.1.0" });
  assert.ok(within(older).getByText(a.versions.downgradeRefused));
  await user.click(within(older).getByRole("button", { name: a.versions.rollback }));
  const confirmation = await screen.findByRole("dialog", { name: fill(a.versions.confirmTitle, { app: "Hello", version: "0.1.0" }) });
  await user.click(within(confirmation).getByRole("button", { name: a.versions.switchForced }));
  await waitFor(() => assert.ok(server.seen.some((entry) => entry.path === "/api/v1/app-catalog/hello/rollback")));
  assert.deepEqual(server.seen.find((entry) => entry.path === "/api/v1/app-catalog/hello/rollback")?.body, { id: 4, force: true });
  assert.ok(await screen.findByText(fill(a.versions.switched, { app: "Hello", version: "0.1.0" })));
  assert.deepEqual(server.unexpected, []);
});

test("the repositories dialog checks for updates, adds a repository, uploads a bundle and shows a last failure", async () => {
  const repos = [
    { name: "builtin", kind: "builtin", url: "", serial: 1, refreshed_at: null, apps: 2, cached: true, error: null },
    { name: "official", kind: "official", url: "", serial: 0, refreshed_at: null, apps: 0, cached: false, error: null },
    { name: "lab", kind: "extra", url: "https://apps.example/index.json", serial: 3, refreshed_at: "2026-12-01T00:00:00Z", apps: 1, cached: true,
      error: { code: "APP_REPOSITORY_UNREACHABLE", params: { url: "https://apps.example/index.json", detail: "HTTP 502" }, message: "m" } },
  ];
  const server = serve({
    "GET /api/v1/app-repositories": () => ok(list(repos)),
    "POST /api/v1/app-repositories/official/refresh": () => ok(repos[1]),
    "POST /api/v1/app-repositories": () => ({ status: 201, body: repos[2] }),
    "POST /api/v1/app-repositories/official/upload": () => ok(repos[1]),
  });
  const user = mount("/apps/catalog?repositories=1");
  const dialog = await screen.findByRole("dialog", { name: a.repositories.title });
  const lab = await within(dialog).findByRole("listitem", { name: "lab" });
  assert.ok(within(lab).getByText(fill(c.apiError.APP_REPOSITORY_UNREACHABLE, { url: "https://apps.example/index.json", detail: "HTTP 502" })));
  assert.equal(within(within(dialog).getByRole("listitem", { name: "builtin" })).queryByRole("button"), null);
  const official = within(dialog).getByRole("listitem", { name: "official" });
  await user.click(within(official).getByRole("button", { name: a.repositories.refresh }));
  assert.ok(await screen.findByText(fill(a.repositories.refreshed, { name: "official" })));
  await user.type(within(dialog).getByLabelText(a.repositories.name), "lab2");
  await user.type(within(dialog).getByLabelText(a.repositories.url), "https://other.example/index.json");
  await user.click(within(dialog).getByRole("button", { name: a.repositories.addButton }));
  await waitFor(() => assert.ok(server.seen.some((entry) => entry.method === "POST" && entry.path === "/api/v1/app-repositories")));
  assert.deepEqual(server.seen.find((entry) => entry.method === "POST" && entry.path === "/api/v1/app-repositories")?.body, { name: "lab2", url: "https://other.example/index.json" });
  const file = new File([new Uint8Array([0x1f, 0x8b, 1, 2])], "apps-index.tar.gz");
  await user.upload(within(dialog).getByLabelText(a.repositories.bundle), file);
  await user.click(within(dialog).getByRole("button", { name: a.repositories.uploadButton }));
  await waitFor(() => assert.ok(server.seen.some((entry) => entry.path === "/api/v1/app-repositories/official/upload")));
  assert.deepEqual(server.seen.find((entry) => entry.path === "/api/v1/app-repositories/official/upload")?.body, { bundle: "H4sBAg==" });
  assert.deepEqual(server.unexpected, []);
});
