#!/usr/bin/env node
// ui-flows carries the console's main operations through in a real browser:
// open, fill, save, read back, delete. ui-check only looks at pages; this says
// whether the operations still work after a component change.
//
// Every control is found by its role and its translated name, never by a class
// or a component library's markup, so replacing a component does not break the
// flow and a control that lost its name does. The result of each operation is
// read from the API, not from the page that claims it.
//
// Run it through test/e2e/ui_flows.py, which starts a throwaway server for each
// build and the stand-in for the cloud API the provider flow saves against
// (UI_FLOWS_AUTODL_ENDPOINT, UI_FLOWS_AUTODL_KEY). Options here:
//   --base URL [--compare URL] [--locales zh,en] [--flows networks,nodes] [--width 1440] [--accepted ids.json] [--out dir]
//
// The first language runs with the console's normal motion, so an animation that
// swallows a click or loses the focus fails here; the others with reduced motion.
// A request that fails or a console error fails the flow it happens in, unless
// the flow says beforehand that the server will refuse (ui.refuses).
//
// With --compare the same flows run on a second build with a server of its own
// and every step is compared like a ui-check state. Exit 1 when a flow fails.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";
import { formFindings } from "./form-rules.mjs";
import { login, observePageNetwork, settle } from "./page-states.mjs";
import { compareStyles, groupChanges, groupsHtml, readStyles } from "./style-diff.mjs";

const args = Object.fromEntries(process.argv.slice(2).flatMap((arg, i, all) => arg.startsWith("--") ? [[arg.slice(2), all[i + 1]]] : []));
const password = args["password-file"] ? readFileSync(args["password-file"], "utf8").trim() : process.env.GPUWORKS_UI_CHECK_PASSWORD;
if (!args.base || !password) throw new Error("give --base, and --password-file or GPUWORKS_UI_CHECK_PASSWORD");
const out = resolve(args.out ?? "ui-flows-report");
const locales = (args.locales ?? "zh,en").split(",");
const width = Number(args.width ?? 1440);
const accepted = new Set(args.accepted ? JSON.parse(readFileSync(args.accepted, "utf8")) : []);

const expect = (condition, message) => { if (!condition) throw new Error(message); };
const literal = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// A name may start with an icon's own name or a required mark.
const named = (text) => new RegExp(`(^|\\s)${literal(text)}$`);

function tools(page, origin, locale, step, refusals) {
  const dictionaries = {};
  // t("networks:form.name", { name }) reads the text the page shows, so a copy change needs no edit here.
  const t = (key, values = {}) => {
    const [file, path] = key.split(":");
    dictionaries[file] ??= JSON.parse(readFileSync(new URL(`../../src/i18n/locales/${locale}/${file}.json`, import.meta.url), "utf8"));
    const text = path.split(".").reduce((node, part) => node?.[part], dictionaries[file]);
    expect(typeof text === "string", `no translation ${key}`);
    return text.replace(/\{\{(\w+)\}\}/g, (_, name) => values[name] ?? "");
  };
  const popup = "[role=dialog], [role=alertdialog], [role=tooltip]";
  const ui = {
    t, page, locale, origin,
    open: async (path) => { await page.goto(origin + path); await settle(page); },
    dialog: () => page.getByRole("dialog").last(),
    button: (scope, key) => scope.getByRole("button", { name: named(t(key)) }).first(),
    field: (scope, key) => scope.getByRole("textbox", { name: named(t(key)) }).first(),
    row: (text) => page.getByRole("row").filter({ hasText: text }).first(),
    click: async (locator) => { await locator.click(); await settle(page); },
    shot: (name) => step(name),
    // The next failing answers on this path are the point of the step. Returns how many came.
    refuses: (path) => { const one = { path, seen: 0 }; refusals.push(one); return () => one.seen; },
    // The API answers for the server, whatever the page shows.
    get: async (path) => { const response = await page.request.get(`${origin}/api/v1/${path}`); expect(response.ok(), `GET ${path}: ${response.status()}`); return response.json(); },
    find: async (path, name) => { const body = await ui.get(path); return (Array.isArray(body) ? body : body.items).find((item) => item.name === name); },
    // Waits for the server to agree: a save closes the dialog before the list is read again.
    until: async (what, read) => { for (let i = 0; i < 24; i++) { const value = await read(); if (value) return value; await page.waitForTimeout(250); } throw new Error(`the server never showed: ${what}`); },
    // Presses the confirming button of the popup that asks `question`.
    confirm: async (question, key) => {
      const box = page.locator(popup).filter({ hasText: question }).filter({ visible: true }).last();
      await box.waitFor();
      await step("确认");
      await box.getByRole("button", { name: named(t(key)) }).last().click();
      await settle(page);
    },
    post: async (path, data) => { const response = await page.request.post(`${origin}/api/v1/${path}`, { data }); expect(response.ok(), `POST ${path}: ${response.status()}`); return response.json(); },
    // Opens a select and takes the choice with this text, whichever library drew it.
    pick: async (combobox, text) => { await ui.click(combobox); await ui.click(page.getByText(text, { exact: true }).filter({ visible: true }).last()); },
  };
  return ui;
}

// Each flow removes what it made, through the page.
const flows = {
  networks: {
    title: "网络：新建、编辑、删除",
    run: async (ui) => {
      const { t } = ui;
      await ui.open("/networks");
      await ui.click(ui.button(ui.page, "networks:actions.create"));
      let dialog = ui.dialog();
      await ui.field(dialog, "networks:form.name").fill("ui-flow-net");
      await ui.field(dialog, "networks:form.description").fill("first");
      await dialog.getByRole("checkbox", { name: t("networks:role.compute"), exact: true }).click();
      await ui.field(dialog, "networks:form.cidr").fill("10.251.0.0/24");
      await ui.shot("填写");
      await ui.click(ui.button(dialog, "networks:actions.save"));
      const made = await ui.until("the new network", () => ui.find("networks", "ui-flow-net"));
      expect(made.description === "first" && made.cidr === "10.251.0.0/24" && made.roles.join() === "compute", `saved ${JSON.stringify(made)}`);
      await ui.open("/networks");
      // The list's own search finds it by a field, says so when nothing matches, and gives the list back.
      const search = ui.page.getByRole("searchbox", { name: t("networks:search"), exact: true });
      await search.fill("10.251");
      await ui.row("ui-flow-net").waitFor();
      await search.fill("no such network");
      await ui.page.getByText(t("networks:noMatch"), { exact: true }).waitFor();
      await ui.click(ui.page.getByRole("button", { name: t("common:picker.clear"), exact: true }).first());
      await ui.click(ui.row("ui-flow-net").getByRole("link", { name: "ui-flow-net" }));
      await ui.shot("详情");
      await ui.click(ui.button(ui.dialog(), "networks:actions.edit"));
      dialog = ui.page.getByRole("dialog", { name: t("networks:form.editTitle"), exact: true });
      expect(await ui.field(dialog, "networks:form.description").inputValue() === "first", "the edit form does not show the saved description");
      await ui.field(dialog, "networks:form.description").fill("second");
      await ui.click(ui.button(dialog, "networks:actions.save"));
      await ui.until("the edited description", async () => (await ui.find("networks", "ui-flow-net")).description === "second");
      await ui.click(ui.button(ui.dialog(), "networks:actions.delete"));
      await ui.confirm(t("networks:actions.confirmDelete", { name: "ui-flow-net" }), "networks:actions.delete");
      await ui.until("the network gone", async () => !await ui.find("networks", "ui-flow-net"));
    },
  },
  columns: {
    title: "列设置：拖动排序、键盘排序、恢复默认",
    run: async (ui) => {
      const { t, page } = ui;
      await ui.open("/networks");
      const headers = async () => (await page.getByRole("columnheader").allInnerTexts()).map((text) => text.trim()).filter(Boolean);
      const settings = () => ui.click(page.getByRole("button", { name: t("common:resourceTable.settings"), exact: true }).first());
      const before = await headers();
      // The handles in order, by the name each has for its column.
      const handles = new RegExp(`^${t("common:resourceTable.dragColumn", { name: "\n" }).split("\n").map(literal).join(".+")}$`);
      const handle = (name) => ui.dialog().getByRole("button", { name, exact: true });
      const movable = () => ui.dialog().getByRole("button", { name: handles }).evaluateAll((els) => els.map((el) => el.getAttribute("aria-label")));
      await settings();
      const start = await movable(), last = start.length - 1;
      expect(last >= 1, `only ${start.length} columns can be moved`);
      // The first column goes below the last one, by the pointer.
      await handle(start[0]).hover(); // once the drawer has stopped sliding in
      const from = await handle(start[0]).boundingBox(), to = await handle(start[last]).boundingBox();
      await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
      await page.mouse.down();
      await page.mouse.move(to.x + to.width / 2, to.y + to.height, { steps: 12 });
      await page.mouse.up();
      await settle(page);
      await handle(start[0]).waitFor();
      await ui.shot("拖动后");
      const dragged = await movable();
      expect(dragged.join() === [...start.slice(1), start[0]].join(), `dragging gave ${dragged.join(", ")}`);
      // It goes back up one place by the keyboard.
      await handle(start[0]).focus();
      for (const key of ["Space", "ArrowUp", "Space"]) { await page.keyboard.press(key); await page.waitForTimeout(100); }
      await settle(page);
      const typed = await movable();
      expect(typed.indexOf(start[0]) === last - 1, `the arrow key gave ${typed.join(", ")}`);
      await page.keyboard.press("Escape");
      await settle(page);
      // The list shows the new order, and still does after it is opened again.
      const after = await headers();
      expect(after.join() !== before.join() && [...after].sort().join() === [...before].sort().join(), `the list still shows ${after.join(", ")}`);
      await ui.open("/networks");
      expect((await headers()).join() === after.join(), "the order was not kept");
      await settings();
      await ui.click(ui.button(ui.dialog(), "common:resourceTable.reset"));
      await page.keyboard.press("Escape");
      await settle(page);
      expect((await headers()).join() === before.join(), "restoring the defaults did not bring the order back");
    },
  },
  storage: {
    title: "存储：添加、编辑、删除",
    run: async (ui) => {
      const { t } = ui;
      await ui.open("/storage");
      await ui.click(ui.button(ui.page, "storage:page.add"));
      const dialog = ui.dialog();
      await ui.shot("空表单");
      await ui.field(dialog, "storage:form.name").fill("ui-flow-store");
      await ui.field(dialog, "storage:form.path").fill("/srv/ui-flow");
      await ui.click(ui.button(dialog, "storage:form.save"));
      const made = await ui.until("the new storage", () => ui.find("storages", "ui-flow-store"));
      expect(made.type === "local" && made.path === "/srv/ui-flow", `saved ${JSON.stringify(made)}`);
      await ui.open("/storage");
      await ui.click(ui.button(ui.row("ui-flow-store"), "storage:actions.edit"));
      await ui.field(ui.dialog(), "storage:form.path").fill("/srv/ui-flow-2");
      await ui.shot("编辑");
      await ui.click(ui.button(ui.dialog(), "storage:form.save"));
      await ui.until("the edited directory", async () => (await ui.find("storages", "ui-flow-store")).path === "/srv/ui-flow-2");
      await ui.open("/storage");
      await ui.click(ui.button(ui.row("ui-flow-store"), "storage:actions.delete"));
      await ui.confirm(t("storage:actions.deleteConfirm", { name: "ui-flow-store" }), "storage:actions.delete");
      await ui.until("the storage gone", async () => !await ui.find("storages", "ui-flow-store"));
    },
  },
  menu: {
    title: "下拉菜单：键盘打开、移动、关闭",
    run: async (ui) => {
      const { t, page } = ui;
      const focused = () => page.evaluate(() => ({ role: document.activeElement?.getAttribute("role") ?? "", text: document.activeElement?.textContent ?? "", label: document.activeElement?.getAttribute("aria-label") ?? "" }));
      await ui.open("/networks");
      await ui.button(page, "common:language.switch").focus();
      await page.keyboard.press("Enter");
      await page.getByRole("menu").waitFor();
      await settle(page);
      await ui.shot("打开");
      const first = await focused();
      expect(first.role.startsWith("menuitem"), `opening left the focus on ${first.role || "the page"}`);
      await page.keyboard.press("ArrowDown");
      const second = await focused();
      expect(second.role.startsWith("menuitem") && second.text !== first.text, `the arrow key did not move: ${second.text}`);
      await page.keyboard.press("Escape");
      await page.getByRole("menu").waitFor({ state: "hidden" });
      await settle(page);
      expect((await focused()).label === t("common:language.switch"), "closing the menu did not return the focus to its button");
    },
  },
  nodes: {
    title: "节点：更多菜单、添加和移除标签",
    run: async (ui) => {
      const { t, page } = ui;
      await ui.post("nodes", { name: "ui-flow-node", server_url: ui.origin });
      const node = async () => (await ui.get("nodes")).items.find((one) => one.name === "ui-flow-node");
      const edit = async () => {
        await ui.click(ui.row("ui-flow-node").getByRole("button").last());
        await page.getByRole("menu").waitFor();
        await ui.shot("更多菜单");
        await ui.click(page.getByRole("menuitem", { name: t("nodes:labels.edit"), exact: true }));
        return ui.dialog();
      };
      await ui.open("/nodes");
      let dialog = await edit();
      await ui.click(ui.button(dialog, "nodes:labels.add"));
      await ui.field(dialog, "nodes:labels.key").fill("ui-flow");
      await ui.field(dialog, "nodes:labels.value").fill("yes");
      await ui.shot("标签弹窗");
      await ui.click(ui.button(dialog, "nodes:action.save"));
      await ui.until("the new label", async () => (await node()).labels?.["ui-flow"] === "yes");
      await ui.open("/nodes");
      dialog = await edit();
      expect(await ui.field(dialog, "nodes:labels.key").inputValue() === "ui-flow", "the dialog does not show the saved label");
      await ui.click(ui.button(dialog, "nodes:labels.remove"));
      await ui.click(ui.button(dialog, "nodes:action.save"));
      await ui.until("the label gone", async () => !("ui-flow" in ((await node()).labels ?? {})));
    },
  },
  apikeys: {
    title: "推理令牌：创建、只显示一次、吊销",
    run: async (ui) => {
      const { t, page } = ui, name = `ui-flow-key-${ui.locale}`; // a revoked token stays listed
      await ui.open("/apikeys");
      await ui.click(ui.button(page, "apikeys:create.button"));
      const dialog = ui.dialog();
      await ui.click(ui.button(dialog, "apikeys:actions.create"));
      expect(!await ui.find("apikeys", name), "an empty form was saved");
      await ui.shot("缺少名称");
      await ui.field(dialog, "apikeys:table.name").fill(name);
      await ui.click(ui.button(dialog, "apikeys:actions.create"));
      const made = await ui.until("the new token", () => ui.find("apikeys", name));
      const shown = await ui.dialog().innerText();
      expect(shown.includes(made.prefix) || await ui.dialog().locator("input").evaluateAll((els, prefix) => els.some((el) => el.value.startsWith(prefix)), made.prefix), "the new token is not shown");
      // No picture here: the dialog shows a working credential.
      await ui.open("/apikeys");
      const row = ui.row(name);
      expect((await row.innerText()).includes(made.prefix), "the list does not show the token's prefix");
      await ui.click(ui.button(row, "apikeys:actions.revoke"));
      await ui.confirm(t("apikeys:revoke.confirm", { name: name }).slice(0, 16), "apikeys:actions.revoke");
      await ui.until("the token revoked", async () => { const now = await ui.find("apikeys", name); return !now || now.revoked_at || now.revoked || now.status === "revoked"; });
    },
  },
  models: {
    title: "模型：注册、列表显示、删除",
    run: async (ui) => {
      const { t, page } = ui;
      await ui.open("/models");
      await ui.click(ui.button(page, "models:action.register"));
      const dialog = ui.dialog();
      await ui.pick(dialog.getByRole("combobox").first(), t("models:source.huggingface"));
      await ui.field(dialog, "models:column.sourceID").fill("example/ui-flow-model");
      await ui.field(dialog, "models:column.name").fill("ui-flow-model");
      await ui.shot("填写");
      await ui.click(ui.button(dialog, "models:register.confirm"));
      await ui.until("the new model", () => ui.find("models", "ui-flow-model"));
      await ui.open("/models");
      await ui.click(page.getByRole("tab", { name: t("models:view.list"), exact: true }));
      await ui.shot("列表显示");
      await ui.click(ui.button(ui.row("ui-flow-model"), "models:action.more"));
      await ui.shot("更多菜单");
      await ui.click(page.getByRole("menuitem", { name: named(t("models:action.deleteModel")) }));
      await ui.confirm("ui-flow-model", "models:action.delete");
      await ui.until("the model gone", async () => !await ui.find("models", "ui-flow-model"));
    },
  },
  providers: {
    title: "外部平台：切换四种类型、拒绝错误密钥、添加、改名、删除",
    run: async (ui) => {
      const { t, page } = ui;
      const before = await ui.get("providers");
      await ui.open("/providers");
      await ui.click(ui.button(page, "providers:page.add"));
      const dialog = ui.dialog(), seen = new Set();
      for (const key of ["category.private_cloud", "config.kubernetesGroup", "config.slurmGroup", "category.public_cloud"]) {
        const tab = dialog.getByRole("tab", { name: t(`providers:${key}`), exact: true });
        await ui.click(tab);
        expect(await tab.getAttribute("aria-selected") === "true", `${key} was not selected`);
        seen.add((await dialog.getByRole("textbox").evaluateAll((els) => els.map((el) => el.getAttribute("aria-label") ?? el.labels?.[0]?.innerText ?? el.placeholder))).join("|"));
        await ui.shot(t(`providers:${key}`));
      }
      expect(seen.size === 4, `only ${seen.size} different forms for four types`);
      await ui.click(ui.button(dialog, "providers:config.add"));
      expect(await dialog.isVisible(), "an empty form closed the dialog");
      await ui.shot("空表单报错");
      await ui.click(ui.button(dialog, "providers:config.cancel"));
      expect((await ui.get("providers")).items.length === before.items.length, "cancelling saved a platform");

      await ui.click(ui.button(page, "providers:page.add"));
      const form = ui.dialog();
      await ui.pick(form.getByRole("combobox").first(), "AutoDL");
      await ui.field(form, "providers:config.name").fill("ui-flow-cloud");
      const secret = form.locator("input[type=password]").first();
      await form.locator("input").filter({ visible: true }).evaluateAll((els) => els.findIndex((el) => /^https?:/.test(el.value))).then((at) => { expect(at >= 0, "the form has no address filled in"); return form.locator("input").filter({ visible: true }).nth(at).fill(process.env.UI_FLOWS_AUTODL_ENDPOINT); });
      await secret.fill("wrong-key");
      const refused = ui.refuses(/^\/api\/v1\/providers(\/|$)/);
      await ui.click(ui.button(form, "providers:config.add"));
      expect(await form.isVisible() && !await ui.find("providers", "ui-flow-cloud"), "a refused key was saved");
      expect(refused() > 0, "the server was not asked about the wrong key");
      await ui.shot("密钥被拒绝");
      await secret.fill(process.env.UI_FLOWS_AUTODL_KEY);
      await ui.click(ui.button(form, "providers:config.add"));
      const made = await ui.until("the new platform", () => ui.find("providers", "ui-flow-cloud"));
      await ui.open("/providers");
      await ui.click(ui.button(ui.row("ui-flow-cloud"), "providers:table.edit"));
      const saved = ui.field(ui.dialog(), "providers:config.name");
      expect(await saved.inputValue() === "ui-flow-cloud", "the edit form does not show the saved name");
      await saved.fill("ui-flow-cloud-2");
      await ui.shot("编辑");
      await ui.click(ui.button(ui.dialog(), "providers:config.save"));
      await ui.until("the new name", async () => (await ui.find("providers", "ui-flow-cloud-2"))?.id === made.id);
      await ui.open("/providers");
      // Two frequent actions show on the row; deleting is under More.
      await ui.click(ui.row("ui-flow-cloud-2").getByRole("button").last());
      await page.getByRole("menu").waitFor();
      await ui.shot("更多菜单");
      await ui.click(page.getByRole("menuitem", { name: t("providers:table.delete"), exact: true }));
      await ui.confirm(t("providers:table.deleteConfirm", { name: "ui-flow-cloud-2" }), "providers:table.delete");
      await ui.until("the platform gone", async () => !await ui.find("providers", "ui-flow-cloud-2"));
    },
  },
};

async function walk(browser, origin, side, locale, names, motion) {
  const context = await browser.newContext({ viewport: { width, height: 900 }, locale: locale === "en" ? "en-US" : "zh-CN", reducedMotion: motion });
  await context.addInitScript((lang) => { try { localStorage.setItem("i18nextLng", lang); } catch {} }, locale);
  // Model pages ask the public hub for a README; the run must not depend on it, or tell it anything.
  await context.route((url) => url.origin !== new URL(origin).origin && /^https?:$/.test(url.protocol), (route) => route.abort());
  const first = await context.newPage();
  await observePageNetwork(first);
  await login(first, origin, "admin", password);
  const results = {};
  // The flows share nothing but the server, so each runs in a tab of its own.
  await Promise.all(names.map(async (name) => {
    const page = await context.newPage();
    page.setDefaultTimeout(8000);
    await observePageNetwork(page);
    const steps = [], errors = [], refusals = [];
    page.on("pageerror", (error) => errors.push(`page error: ${String(error).slice(0, 200)}`));
    // The browser's own line about a failed request names no path; the response does.
    page.on("console", (message) => { if (message.type() === "error" && !/Failed to load resource/.test(message.text())) errors.push(`console: ${message.text().slice(0, 200)}`); });
    page.on("response", (response) => {
      if (response.status() < 400) return;
      const path = new URL(response.url()).pathname, expected = response.status() < 500 && refusals.find((one) => one.path.test(path));
      if (expected) expected.seen++;
      else errors.push(`${response.request().method()} ${path}: ${response.status()}`);
    });
    const step = async (label) => {
      await page.mouse.move(0, 0);
      const file = `${locale}-${name}-${steps.length + 1}.${side}.png`;
      await page.screenshot({ path: join(out, "shots", file) });
      const entry = { label, file, styles: await page.evaluate(readStyles), findings: [] };
      steps.push(entry);
      return entry;
    };
    const ui = tools(page, origin, locale, async (label) => {
      const entry = await step(label);
      // Moves the focus through the fields, which closes an open menu: forms only.
      if (!await page.getByRole("menu").count()) entry.findings = (await page.evaluate(formFindings)).map((one) => `${one.rule} ${one.element} — ${one.detail}`);
    }, refusals);
    let failure = null;
    try { await flows[name].run(ui); }
    catch (error) { failure = String(error.message ?? error).split("\n").slice(0, 4).join(" ").slice(0, 400); if (name !== "apikeys") await step("失败时").catch(() => {}); }
    results[name] = { failure: [failure, ...new Set(errors)].filter(Boolean).slice(0, 5).join("; ") || null, steps };
    await page.close();
  }));
  await context.close();
  return results;
}

mkdirSync(join(out, "shots"), { recursive: true });
const names = args.flows ? args.flows.split(",") : Object.keys(flows);
const browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: process.env.CI ? undefined : "chrome" });
const rows = [], entries = [];
for (const [at, locale] of locales.entries()) {
  const motion = at === 0 ? "no-preference" : "reduce";
  const [now, old] = await Promise.all([walk(browser, args.base.replace(/\/$/, ""), "head", locale, names, motion), args.compare ? walk(browser, args.compare.replace(/\/$/, ""), "base", locale, names, motion) : {}]);
  for (const name of names) {
    const { failure, steps } = now[name], findings = steps.flatMap((step) => step.findings.map((one) => `${step.label}: ${one}`));
    for (const [i, step] of steps.entries()) {
      const before = old[name]?.steps[i];
      if (before?.label === step.label) entries.push({ place: `${name} ${step.label} (${locale})`, ...compareStyles(before.styles, step.styles) });
    }
    rows.push({ name, locale, failure, findings, before: args.compare ? old[name].failure : undefined, steps: steps.map((step, i) => ({ label: step.label, head: step.file, base: old[name]?.steps[i]?.label === step.label ? old[name].steps[i].file : null })) });
    console.log(`${failure || findings.length ? "✗" : "✓"} ${locale} ${flows[name].title}${failure ? `\n    ${failure}` : ""}${findings.map((one) => `\n    ${one}`).join("")}${args.compare && old[name].failure ? `\n    also failed on the compared build: ${old[name].failure}` : ""}`);
  }
}
await browser.close();
const groups = groupChanges(entries), escape = (value) => String(value).replace(/[&<>]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c]));
writeFileSync(join(out, "results.json"), JSON.stringify(rows, null, 1));
if (args.compare) writeFileSync(join(out, "groups.json"), JSON.stringify(groups, null, 1));
writeFileSync(join(out, "index.html"), `<!doctype html><meta charset="utf-8"><title>操作巡检</title>
<style>body{font:14px -apple-system,"PingFang SC",sans-serif;margin:24px;color:#00030a}h3{margin:20px 0 6px}table{border-collapse:collapse;width:100%}th,td{border:1px solid #e5e7eb;padding:6px 8px;text-align:left}i{display:inline-block;width:12px;height:12px;border:1px solid #ccc;margin-right:6px;vertical-align:-2px}.shots{display:flex;gap:12px}figure{margin:0;flex:1}img{width:100%;border:1px solid #e5e7eb}figcaption{font-size:12px;color:#555}.bad{color:#a74a00}</style>
<h1>操作巡检</h1>${rows.map((row) => `<h2>${row.failure || row.findings.length ? "✗" : "✓"} ${escape(flows[row.name].title)} · ${row.locale}</h2>${[row.failure, ...row.findings].filter(Boolean).map((one) => `<p class="bad">${escape(one)}</p>`).join("")}${row.steps.map((step) => `<h3>${escape(step.label)}</h3><div class="shots">${step.base ? `<figure><img loading="lazy" src="shots/${step.base}"><figcaption>原来</figcaption></figure>` : ""}<figure><img loading="lazy" src="shots/${step.head}"><figcaption>现在</figcaption></figure></div>`).join("")}`).join("")}
${args.compare ? `<h2>按组件合并的变化</h2>${groupsHtml(groups, accepted)}` : ""}`);
const failed = rows.filter((row) => row.failure || row.findings.length);
console.log(`${rows.length} flows, ${failed.length} failed, report: ${join(out, "index.html")}`);
process.exit(failed.length ? 1 : 0);
