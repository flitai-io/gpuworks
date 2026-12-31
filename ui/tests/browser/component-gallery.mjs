#!/usr/bin/env node
// Checks popup geometry on one build, or compares two builds and reports changes per
// component. Use it first when Zeron is upgraded: the page stays the same size
// however many pages the console gains.
//
//   node tests/browser/component-gallery.mjs [--out dir]
//   node tests/browser/component-gallery.mjs --base-src <old checkout>/ui/src [--out dir] [--accepted ids.json]
//
// The old checkout needs its own ui/node_modules (a link to this one will do).
// Exit 1 when a sample fails to render or open; differences never fail the run.
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { createServer } from "node:http";
import { extname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { optionSamples } from "./gallery/optionSamples.mjs";
import { popupFindings } from "./popup-rules.mjs";
import { chromium } from "playwright-core";
import { compareStyles, groupChanges, groupsHtml, readStyles } from "./style-diff.mjs";

const args = Object.fromEntries(process.argv.slice(2).flatMap((arg, i, all) => arg.startsWith("--") ? [[arg.slice(2), all[i + 1]]] : []));
const compare = "base-src" in args;
const out = resolve(args.out ?? "component-gallery-report");
const accepted = new Set(args.accepted ? JSON.parse(readFileSync(args.accepted, "utf8")) : []);
const ui = fileURLToPath(new URL("../../", import.meta.url));
const config = fileURLToPath(new URL("./gallery/vite.config.ts", import.meta.url));

const build = (src, dir) => new Promise((ok, fail) => {
  const child = spawn(process.execPath, [join(ui, "node_modules/vite/bin/vite.js"), "build", "--mode", compare ? "production" : "popup", "--config", config, "--logLevel", "error"], { cwd: ui, stdio: "inherit", env: { ...process.env, GALLERY_SRC: src, GALLERY_OUT: dir } });
  child.on("exit", (code) => code === 0 ? ok() : fail(new Error(`gallery build failed for ${src}`)));
});
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
const serve = (dir) => new Promise((ok) => {
  const server = createServer((request, response) => {
    const path = new URL(request.url, "http://x").pathname;
    try { response.setHeader("content-type", types[extname(path)] ?? "text/html"); response.end(readFileSync(join(dir, path === "/" ? "index.html" : path))); }
    catch { response.statusCode = 404; response.end(); }
  }).listen(0, "127.0.0.1", () => ok(server));
});

// What a sample must look like on this build, where a picture is easily passed
// over. Runs in the page; returns what is wrong, or null.
const expected = {
  "select/open": () => {
    const text = document.querySelectorAll('[role=option] > .truncate')[1];
    return text && getComputedStyle(text).whiteSpace === "nowrap" && getComputedStyle(text).textOverflow === "ellipsis"
      ? null : "plain options must stay on one ellipsized line";
  },
  "options/feature": () => {
    const hints = [...document.querySelectorAll('[role=option] small')].filter(el => el.textContent.startsWith("--"));
    const wrapped = hints.some(el => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return range.getClientRects().length > 1;
    });
    return wrapped ? null : "no flag hint wraps onto a second line";
  },
  // Without the tint a selected row is white where its pinned cell covers it.
  "data-table/rows": () => {
    const row = document.querySelector('[data-gallery="data-table/rows"] tr[data-state=selected]');
    const cell = [...(row?.querySelectorAll("td") ?? [])].find((one) => getComputedStyle(one).position === "sticky");
    if (!cell) return "no pinned cell in a selected row";
    return getComputedStyle(cell).backgroundImage.includes("gradient(") ? null : "the pinned cell of a selected row has no selection colour";
  },
};

async function walk(browser, origin, side, language, width) {
  const locale = compare ? language : `${language}-${width}`;
  const page = await browser.newPage({ viewport: { width, height: 800 }, reducedMotion: "reduce" });
  const problems = [], samples = {};
  // Which sample was up when it happened; React reports a wrong prop only on the console.
  let current = "";
  page.on("pageerror", (error) => problems.push(`${side} ${locale} ${current}: ${String(error).slice(0, 200)}`));
  page.on("console", (message) => { if (message.type() === "error") problems.push(`${side} ${locale} ${current}: ${message.text().slice(0, 200)}`); });
  const screenshot = id => page.screenshot({ path: join(out, "shots", `${locale}-${id.replace("/", "-")}.${side}.png`) });
  await page.goto(`${origin}/?lang=${language}`);
  if (!await page.locator("[data-gallery]").first().waitFor({ timeout: 10000 }).then(() => true, () => false)) {
    problems.push(`${side} ${locale}: the gallery did not render`);
    await screenshot("gallery");
    await page.close();
    return { samples, problems };
  }
  await page.evaluate(() => document.fonts.ready);
  const ids = await page.locator("[data-gallery]").evaluateAll(els => els.map(({ dataset }) => ({
    id: dataset.gallery, open: "galleryOpen" in dataset, focus: "galleryFocus" in dataset,
    input: "galleryInput" in dataset, label: dataset.galleryLabel, query: dataset.galleryQuery,
  })));
  // A sample declared in a file can still be missing from the mounted gallery.
  const lists = new Set(["select/open", "menu/open", "combobox/open", "options/ssh-key", "options/column-filter", ...Object.values(optionSamples)]);
  if (!compare) for (const id of lists) {
    if (!ids.some(sample => sample.id === id && sample.open)) {
      problems.push(`${side} ${locale} ${id}: missing open sample`);
      await screenshot(id);
    }
  }
  for (const { id, open, focus, input, label, query } of ids) {
    if (!compare && !lists.has(id)) continue;
    current = id;
    const section = page.locator(`[data-gallery="${id}"]`), file = `${locale}-${id.replace("/", "-")}.${side}.png`;
    const before = problems.length;
    try {
      // A toast or imperative dialog can outlive its React tree.
      await page.goto(`${origin}/?lang=${language}&sample=${id}#${id}`);
      await page.locator(`main[data-sample="${id}"]`).waitFor();
      await section.waitFor();
      await page.mouse.move(width - 10, 790);
      if (focus) await page.keyboard.press("Tab");
      if (open) {
        const trigger = label ? section.getByRole("combobox", { name: label, exact: true }) : section.locator(input ? "input" : "button").first();
        await trigger.click({ timeout: 5000 });
        if (query) await trigger.fill(query);
        await page.mouse.move(width - 10, 790);
        const popup = page.locator(["[role=listbox]", "[role=menu]", "[role=dialog]", "[role=tooltip]", "[data-slot=popover-content]", "[role=alertdialog]", "ol [aria-atomic=true]"].map((one) => `${one}:visible`).join(", ")).first();
        await popup.waitFor({ timeout: 5000 }).catch(() => problems.push(`${side} ${locale} ${id}: nothing opened`));
      }
      if (lists.has(id)) {
        const rows = page.locator(":is([role=option], [role=menuitem], [role=menuitemradio], [role=menuitemcheckbox], [data-slot=checkbox-group-item]):visible");
        await rows.first().waitFor({ timeout: 5000 })
          .catch(() => problems.push(`${side} ${locale} ${id}: no visible popup row`));
      }
      if (focus && /^(tooltip|help-tip|disabled-reason)\//.test(id)) {
        await page.getByRole("tooltip").first().waitFor({ timeout: 5000 });
      }
      if (open || focus) {
        await page.evaluate(async () => {
          await document.fonts.ready;
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        });
        await page.waitForFunction(() => document.getAnimations().every(animation =>
          animation.playState !== "running" || animation.effect.getTiming().iterations === Infinity));
      }
      if (compare) {
        if (open || id.startsWith("tooltip/") || id.startsWith("help-tip/")) await page.screenshot({ path: join(out, "shots", file) });
        else await section.screenshot({ path: join(out, "shots", file) });
      }
      const wrong = side === "head" && expected[id] ? await page.evaluate(expected[id]) : null;
      if (wrong) problems.push(`${side} ${locale} ${id}: ${wrong}`);
      if (compare) {
        samples[id] = { file, styles: await page.evaluate(readStyles) };
      } else {
        const result = await page.evaluate(popupFindings);
        samples[id] = result;
        if (!result.checked.rows) problems.push(`${locale} ${id}: popup geometry checked no rows`);
        for (const { rule, element, detail } of result.findings) problems.push(`${locale} ${id}: ${rule} ${element} ${detail}`);
      }
    } catch (error) {
      await screenshot(id);
      throw error;
    }
    if (!compare && problems.length > before) await screenshot(id);
  }
  await page.close();
  return { samples, problems };
}

mkdirSync(join(out, "shots"), { recursive: true });
// The builds are large and only needed while the page is photographed.
const work = mkdtempSync(join(tmpdir(), "gpuworks-gallery-"));
process.on("exit", () => rmSync(work, { recursive: true, force: true }));
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => process.exit(1));
const dirs = { base: join(work, "base"), head: join(work, "head") };
const sources = { head: join(ui, "src") };
if (compare) sources.base = resolve(args["base-src"]);
const servers = await Promise.all(Object.entries(sources).map(async ([side, src]) => {
  await build(src, dirs[side]);
  return serve(dirs[side]);
}));
const [head, base] = servers.map(server => `http://127.0.0.1:${server.address().port}`);
const browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: process.env.CI ? undefined : "chrome" });
const problems = [], entries = [], shots = [], measurements = {};
try {
  async function checkLocale(locale, width) {
    const [now, old] = await Promise.all([walk(browser, head, "head", locale, width), compare && walk(browser, base, "base", locale, width)]);
    problems.push(...now.problems);
    if (!compare) {
      measurements[`${locale}-${width}`] = now.samples;
      return;
    }
    problems.push(...old.problems);
    for (const [id, sample] of Object.entries(now.samples)) {
      entries.push({ place: `${id} (${locale})`, ...compareStyles(old.samples[id]?.styles ?? [], sample.styles) });
      if (locale === "zh") shots.push({ id, base: old.samples[id]?.file, head: sample.file });
    }
  }
  // Long comparison runs retain more renderer memory.
  if (compare) {
    await checkLocale("zh", 1280);
    await checkLocale("en", 1280);
  } else {
    await Promise.all(["zh", "en"].flatMap(locale => [1280, 390].map(width => checkLocale(locale, width))));
  }
} finally {
  await browser.close();
  servers.forEach(server => server.close());
}

if (!compare) {
  writeFileSync(join(out, "measurements.json"), JSON.stringify({ measurements, problems }, null, 2));
  const samples = Object.values(measurements).flatMap(Object.values);
  const total = key => samples.reduce((sum, sample) => sum + sample.checked[key], 0);
  problems.forEach(p => console.log(`✗ ${p}`));
  console.log(`${samples.length} samples (zh + en, 1280 + 390), ${total("popups")} popups, ${total("rows")} rows, ${problems.length} problems, report: ${out}`);
  process.exit(problems.length ? 1 : 0);
}

const groups = groupChanges(entries);
writeFileSync(join(out, "groups.json"), JSON.stringify(groups, null, 1));
writeFileSync(join(out, "index.html"), `<!doctype html><meta charset="utf-8"><title>组件样板对比</title>
<style>body{font:14px -apple-system,"PingFang SC",sans-serif;margin:24px;color:#00030a}h3{margin:20px 0 6px}table{border-collapse:collapse;width:100%}th,td{border:1px solid #e5e7eb;padding:6px 8px;text-align:left}i{display:inline-block;width:12px;height:12px;border:1px solid #ccc;margin-right:6px;vertical-align:-2px}.shots{display:flex;gap:12px}figure{margin:0;flex:1}img{max-width:100%;border:1px solid #e5e7eb}figcaption{font-size:12px;color:#555}ul{color:#a74a00}</style>
<h1>组件样板对比</h1><p>${shots.length} 个样板，中英文各一遍。</p>${problems.length ? `<ul>${problems.map((p) => `<li>${p.replace(/</g, "&lt;")}</li>`).join("")}</ul>` : ""}
<h2>样板截图</h2>${shots.map((s) => `<h3>${s.id}</h3><div class="shots"><figure><img loading="lazy" src="shots/${s.base}"><figcaption>原来</figcaption></figure><figure><img loading="lazy" src="shots/${s.head}"><figcaption>现在</figcaption></figure></div>`).join("")}
<h2>变化明细</h2>${groupsHtml(groups, accepted)}`);
problems.forEach((p) => console.log(`✗ ${p}`));
console.log(`${shots.length} samples, ${groups.length} changes, ${problems.length} problems, report: ${join(out, "index.html")}`);
process.exit(problems.length ? 1 : 0);
