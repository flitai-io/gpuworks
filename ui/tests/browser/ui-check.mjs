#!/usr/bin/env node
// ui-check walks the console in a real browser and fails on layout faults a
// person would see: text covered by another element, two texts drawn on top
// of each other, a control stretched far past its content, a page or dialog
// that scrolls sideways, a control with two focus marks, form labels of mixed
// size or off their control's edge, a control that is out of reach, cut off or
// covered, a dialog taller than 80% of the window or whose buttons leave it,
// failed requests and console errors. It discovers the states to look at itself, so a new page, drawer, tab or header dialog is covered without
// registering it: every menu page (or the pages given), the first row's
// detail drawer and each of its tabs, and each dialog the page header opens.
// With --compare it also photographs the same states on a second build (the
// target branch) and reports the ones that look different, for a person to
// confirm; that part never fails the run. The report starts with those changes
// merged per component (style-diff.mjs), so one change is confirmed once. What
// does fail it: a state or a control the second build has and this one does not,
// and a control that shrank below 24px. A change that was meant to do so names
// the finding's id in accepted-changes.json, or in the file given by --accepted.
//
//   node tests/browser/ui-check.mjs --base http://127.0.0.1:5210 \
//     --password-file /path/pw [--compare http://127.0.0.1:5216] \
//     [--routes /nodes,/gpus | --affected routes.json] [--widths 1440,1024] \
//     [--locales zh] [--themes light,dark] [--accepted ids.json] [--out ui-check-report] \
//     [--concurrency 2]
//
// --concurrency walks that many combinations of theme, language and width at
// once, each in browser contexts of its own. The report keeps their order; the
// log lines of different combinations mix.
//
// The server must be a disposable one (`gpuworks experience`): the checker
// opens create dialogs and closes them, but never submits. Exit 1 on a hard
// finding; the report is <out>/index.html.
import { mkdirSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";
import { setCheckPreferences, themeScreenshot } from "./check-theme.mjs";
import { textContrast } from "./text-contrast.mjs";
import { tableLinkFindings } from "./table-link-rules.mjs";
import { compareControls, controlFindings, SELECTORS, showsNotFound } from "./control-rules.mjs";
import { formFindings } from "./form-rules.mjs";
import { checkRules } from "./rule-fixtures.mjs";
import { compareStyles, explainedBoxes, groupChanges, groupsHtml, readStyles } from "./style-diff.mjs";
import { login, states, observePageNetwork, inspectPopups, missedPopups, settleWithin, takeWaits } from "./page-states.mjs";
import { describe, settleReport } from "./settle-report.mjs";
import { inParallel } from "./in-parallel.mjs";

const args = Object.fromEntries(process.argv.slice(2).reduce((pairs, arg, index, all) => {
  if (arg.startsWith("--")) pairs.push([arg.slice(2), all[index + 1]?.startsWith("--") || all[index + 1] == null ? "1" : all[index + 1]]);
  return pairs;
}, []));
const base = (args.base ?? "http://127.0.0.1:5210").replace(/\/$/, "");
const compare = args.compare?.replace(/\/$/, "");
const out = resolve(args.out ?? "ui-check-report");
const widths = (args.widths ?? "1440,1024").split(",").map(Number);
const locales = (args.locales ?? "zh").split(",");
const themes = (args.themes ?? "light,dark").split(",");
if (themes.some((name) => !["light", "dark"].includes(name))) throw new Error("expected light or dark");
const concurrency = Number(args.concurrency ?? 1);
if (!Number.isInteger(concurrency) || concurrency < 1) throw new Error("expected --concurrency 1 or more");
const user = args.user ?? "admin";
const password = args["password-file"] ? readFileSync(args["password-file"], "utf8").trim() : process.env.GPUWORKS_UI_CHECK_PASSWORD;
// Ids of component changes a person has confirmed (groups.json lists them).
const accepted = new Set([new URL("./accepted-changes.json", import.meta.url), ...(args.accepted ? [args.accepted] : [])].flatMap((file) => JSON.parse(readFileSync(file, "utf8"))));
if (!password) throw new Error("give --password-file or GPUWORKS_UI_CHECK_PASSWORD");

// Pages from the menu (ui/src/navigation.tsx keys) plus the ones reached from them.
const menuRoutes = [...readFileSync(new URL("../../src/navigation.tsx", import.meta.url), "utf8").matchAll(/key:\s*"(\/[^"]*)"/g)].map((m) => m[1]);
const extraRoutes = ["/deploy"];
let routes = args.routes ? args.routes.split(",") : [...menuRoutes, ...extraRoutes];
if (args.affected) {
  const affected = JSON.parse(readFileSync(args.affected, "utf8"));
  if (!affected.includes("*")) routes = routes.filter((route) => affected.some((page) => route === page || route.startsWith(`${page}/`)));
}

// Requests that fail on their own in the disposable environment, not because of
// the UI: name the path and the status, never a status alone.
const expectedFailures = [
  { status: 401, path: /^\/api\/v1\/auth\/me$/ }, // asked before signing in
  // The experience environment refuses these (EXPERIENCE_UNSUPPORTED), and its cloud account is made up.
  { status: 403, path: /^\/api\/v1\/(updates(\/prefetch)?|ssh-key|users)$/ },
  { status: 424, path: /^\/api\/v1\/providers\/\d+\/(hpc-)?clusters$/ },
];
function consoleFault(message) {
  if (message.type() !== "error") return null;
  const text = message.text(), status = Number(/the server responded with a status of (\d+)/.exec(text)?.[1]);
  if (!status) return text.slice(0, 200);
  let path = message.location().url;
  try { path = new URL(path).pathname; } catch {}
  return expectedFailures.some((one) => one.status === status && one.path.test(path)) ? null : `${status} ${path}`;
}

const ruleScript = ({ transient: transientSelector, dialogs: dialogSelector }) => {
  const visible = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.visibility !== "hidden" && Number(s.opacity) > 0.05; };
  const dialogs = [...document.querySelectorAll(dialogSelector)].filter(visible);
  const root = dialogs.at(-1) ?? document.querySelector(".app-shell") ?? document.body;
  const transient = (el) => el.closest(transientSelector);
  const name = (el) => {
    const text = (el.innerText || el.getAttribute("aria-label") || "").trim().replace(/\s+/g, " ").slice(0, 40);
    return `${el.tagName.toLowerCase()}${el.id ? `#${el.id}` : ""}${typeof el.className === "string" && el.className ? "." + el.className.trim().split(/\s+/).slice(0, 2).join(".") : ""} "${text}"`;
  };
  const findings = [];
  const add = (rule, el, detail) => { if (findings.length < 60) findings.push({ rule, element: name(el), detail, box: (({ x, y, width, height }) => ({ x: Math.round(x), y: Math.round(y), w: Math.round(width), h: Math.round(height) }))(el.getBoundingClientRect()) }); };

  // The part of a rect that is actually shown: cut by every overflow box it sits in,
  // its own included (text-overflow: ellipsis clips the text node's full width).
  const shown = (el, r) => {
    let { left, top, right, bottom } = r;
    for (let a = el; a && a !== document.documentElement; a = a.parentElement) {
      const s = getComputedStyle(a);
      if (s.clip !== "auto" && s.position === "absolute") return null;
      if (s.overflowX === "visible" && s.overflowY === "visible") continue;
      const b = a.getBoundingClientRect();
      left = Math.max(left, b.left); top = Math.max(top, b.top); right = Math.min(right, b.right); bottom = Math.min(bottom, b.bottom);
      if (right - left < 2 || bottom - top < 2) return null;
    }
    return { left, top, right, bottom, width: right - left, height: bottom - top };
  };
  const clipped = (el, x, y) => { const r = shown(el, { left: x, top: y, right: x + 3, bottom: y + 3 }); return !r; };
  // Text pieces: one rect per text node line.
  const pieces = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (!node.textContent.trim()) continue;
    const el = node.parentElement;
    if (!el || !visible(el) || el.closest("[aria-hidden=true], script, style, svg, canvas, .sr-only") || transient(el)) continue;
    const range = document.createRange(); range.selectNodeContents(node);
    for (const raw of range.getClientRects()) {
      if (raw.width <= 2 || raw.height <= 4) continue;
      const r = shown(el, raw);
      if (r && r.bottom > 0 && r.top < innerHeight && r.right > 0 && r.left < innerWidth) pieces.push({ el, r });
    }
  }
  // A pinned (sticky) table column is meant to slide over the cells beside it. Other sticky
  // bars (tabs, headers) must not cover anything before the user scrolls.
  const sticky = (el) => { for (let a = el; a && a !== document.body; a = a.parentElement) if (getComputedStyle(a).position === "sticky" && a.closest("table")) return true; return false; };
  // Does the element draw anything at this point: a fill, an image or a control.
  const paints = (el) => {
    const s = getComputedStyle(el);
    if (el.closest("svg")) return false; // a chart's own shapes around its labels
    return (s.backgroundColor !== "rgba(0, 0, 0, 0)" && s.backgroundColor !== "transparent") || s.backgroundImage !== "none" || /^(IMG|CANVAS|VIDEO)$/.test(el.tagName);
  };
  const formOverlay = (el) => /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName);
  // 1. Covered text: what is drawn at the text's own points must be the text, not a filled element above it.
  const coveredSeen = new Set();
  for (const { el, r } of pieces) {
    if (coveredSeen.has(el)) continue;
    for (const [x, y] of [[r.left + r.width / 2, r.top + r.height / 2], [r.left + r.width / 2, r.top + Math.min(3, r.height / 3)]]) {
      const hit = document.elementFromPoint(x, y);
      if (!hit || hit === el || el.contains(hit) || hit.contains(el) || transient(hit) || formOverlay(hit) || formOverlay(el)) continue;
      // The covering element counts if it, or anything it sits in that does not also hold the text, draws a fill.
      let painter = null;
      for (let c = hit; c && !c.contains(el); c = c.parentElement) if (paints(c)) { painter = c; break; }
      if (clipped(el, x, y) || sticky(hit) || !painter) continue;
      add("covered-text", el, `covered by ${name(hit)}`); coveredSeen.add(el); break;
    }
  }
  // 2. Two texts drawn over each other.
  const overlapSeen = new Set();
  for (let i = 0; i < pieces.length; i++) for (let j = i + 1; j < pieces.length; j++) {
    const a = pieces[i], b = pieces[j];
    if (a.el === b.el || a.el.contains(b.el) || b.el.contains(a.el) || sticky(a.el) || sticky(b.el)) continue;
    const w = Math.min(a.r.right, b.r.right) - Math.max(a.r.left, b.r.left), h = Math.min(a.r.bottom, b.r.bottom) - Math.max(a.r.top, b.r.top);
    if (w <= 0 || h <= 0) continue;
    const area = Math.min(a.r.width * a.r.height, b.r.width * b.r.height);
    const key = [a.el, b.el].map(name).sort().join("|");
    if ((w * h) / area > 0.3 && !overlapSeen.has(key)) { overlapSeen.add(key); add("text-overlap", a.el, `over ${name(b.el)}`); }
  }
  // 3. A control stretched far past its content (a switch or a short button as wide as its row).
  for (const el of root.querySelectorAll("[role=switch], button, [role=button]")) {
    if (!visible(el) || transient(el) || el.closest("[data-ui-check-allow=wide]") || /\bw-full\b/.test(el.className)) continue;
    const r = el.getBoundingClientRect();
    if (el.getAttribute("role") === "switch") { if (r.width > 120) add("stretched-control", el, `switch ${Math.round(r.width)}px wide`); continue; }
    const label = (el.innerText || "").trim();
    if (!label || label.length > 12) continue;
    const range = document.createRange(); range.selectNodeContents(el);
    const content = range.getBoundingClientRect().width;
    if (r.width > 260 && r.width > content * 4 + 48) add("stretched-control", el, `${Math.round(r.width)}px for ${Math.round(content)}px of content`);
  }
  // 3b. An empty list's placeholder off the middle of what is shown: a table wider than its
  // container centers it across columns scrolled out of view unless it holds to the visible part.
  for (const el of root.querySelectorAll("[data-slot=table-container] [data-slot=empty]")) {
    if (!visible(el)) continue;
    const box = el.closest("[data-slot=table-container]").getBoundingClientRect(), media = (el.querySelector("[data-slot=empty-media]") ?? el).getBoundingClientRect();
    const off = Math.round(media.left + media.width / 2 - (box.left + box.width / 2));
    if (Math.abs(off) > 8) add("empty-off-center", el, `${off}px from the middle of the visible table`);
  }
  // 4. Sideways scrolling.
  if (document.documentElement.scrollWidth > innerWidth + 1) add("page-overflow-x", document.documentElement, `${document.documentElement.scrollWidth}px > ${innerWidth}px`);
  for (const d of dialogs) if (d.scrollWidth > d.clientWidth + 1 && getComputedStyle(d).overflowX !== "visible") add("dialog-overflow-x", d, `${d.scrollWidth}px > ${d.clientWidth}px`);
  // Font sizes in use, reported for the page-look review (not a finding).
  const sizes = {};
  for (const { el } of pieces) { const s = getComputedStyle(el).fontSize; sizes[s] = (sizes[s] ?? 0) + 1; }
  return { findings, sizes, scope: dialogs.length ? "dialog" : "page" };
};

// Letters of any script survive, so Chinese tab and dialog names do not
// collapse onto their page's file.
const safe = (value) => value.replace(/[^\p{L}\p{N}]+/gu, "-").replace(/^-|-$/g, "").slice(0, 80) || "root";
// States come in this order on both builds; a base state of a later kind waits for its turn.
const kindOrder = { page: 0, "detail-page": 1, drawer: 2, "drawer-tab": 3, dialog: 4 };
// An expanded row follows the state it is in: one of another state, or a
// different state altogether, is past the row, and a row of an earlier state is before it.
const rowOf = (state) => state.kind === "expanded-row" ? state.id.split(" · expanded row ") : null;
const comesLater = (candidate, state) => {
  const row = rowOf(candidate), now = rowOf(state);
  if (!now) return !row && kindOrder[candidate.kind] > kindOrder[state.kind];
  return !row || row[0] !== now[0] || Number(row[1]) > Number(now[1]);
};

async function run() {
  mkdirSync(join(out, "shots"), { recursive: true });
  const browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: process.env.CI ? undefined : "chrome" });
  console.log(`${await checkRules(browser)} rule samples behave`);
  const settles = settleReport(settleWithin);
  const places = themes.flatMap((theme) => locales.flatMap((locale) => widths.map((width) => ({ theme, locale, width }))));
  const walks = await inParallel(places, concurrency, async (place) => {
    const { theme, locale, width } = place;
    // This combination's own. The names of its pictures start with the
    // combination, so they need to differ only from each other.
    const results = [], checked = {};
    const count = (found) => { for (const [name, n] of Object.entries(found)) checked[name] = (checked[name] ?? 0) + n; };
    const make = async (origin, baseline = false) => {
      const context = await browser.newContext({ colorScheme: theme, viewport: { width, height: width >= 1280 ? 900 : 768 }, locale: locale === "en" ? "en-US" : "zh-CN" });
      await context.addInitScript(setCheckPreferences, { locale, theme, baseline });
      const page = await context.newPage();
      await observePageNetwork(page);
      const errors = [];
      page.on("console", (m) => { const fault = consoleFault(m); if (fault) errors.push(fault); });
      page.on("pageerror", (e) => errors.push(`pageerror: ${String(e).slice(0, 200)}`));
      await login(page, origin, user, password);
      return { context, page, errors };
    };
    const head = await make(base);
    let includeShell = true;
    const ref = compare ? await make(compare, true) : null;
    for (const route of routes) {
      // Both builds walk to their next state at the same time; each waits out
      // its own page, so walking them in turn doubled the time of every state.
      const headStates = states(head.page, base, route);
      const refStates = ref ? states(ref.page, compare, route) : null;
      let pending = null;
      // Base states this build did not show when they came up. One may still come later.
      const passed = [], shown = new Set();
      const pass = async (state) => {
        const file = `${theme}-${locale}-${width}-${safe(state.id)}.base-only.png`;
        await themeScreenshot(ref.page, theme, join(out, "shots", file));
        passed.push({ ...state, file });
      };
      // The base build's next state, already on its way. The handler keeps a
      // failure from being reported before the loop gets to await it.
      const advance = () => { const next = refStates.next(); next.catch(() => {}); return next; };
      let ahead = refStates ? advance() : null;
      const nextRefState = async () => {
        if (pending) { const state = pending; pending = null; return state; }
        const next = ahead ?? advance(); ahead = null;
        const state = (await next).value;
        settles.add("base", place, state?.id ?? route, takeWaits(ref.page));
        return state;
      };
      for (let step = await headStates.next(); !step.done; step = await headStates.next()) {
        const state = step.value;
        shown.add(state.id);
        settles.add("head", place, state.id, takeWaits(head.page));
        // Everything since the last state: a page fails while it loads, before it is looked at.
        const errors = head.errors.splice(0);
        await head.page.mouse.move(0, 0);
        const check = await head.page.evaluate(ruleScript, SELECTORS);
        check.findings.push(...await head.page.evaluate(tableLinkFindings));
        const contrast = theme === "dark" ? await textContrast(head.page) : null;
        if (contrast) check.findings.push(...contrast.findings);
        let file = `${theme}-${locale}-${width}-${safe(state.id)}`;
        for (let n = 2; results.some((entry) => entry.file === file); n++) file = `${theme}-${locale}-${width}-${safe(state.id)}-${n}`;
        await themeScreenshot(head.page, theme, join(out, "shots", `${file}.png`));
        const styles = refStates ? await head.page.evaluate(readStyles) : null;
        // After the screenshot: these scroll, resize the window and move the focus.
        const reach = await head.page.evaluate(controlFindings, SELECTORS);
        check.findings.push(...reach.findings);
        count(reach.checked);
        if (reach.checked.centred || reach.checked.footers) {
          const size = head.page.viewportSize();
          await head.page.setViewportSize({ width: size.width, height: 560 });
          await head.page.waitForTimeout(150);
          const low = (await head.page.evaluate(controlFindings, SELECTORS)).findings.filter((one) => one.rule.startsWith("dialog-"));
          check.findings.push(...low.map((one) => ({ ...one, detail: `${one.detail}, in a window 560px high` })));
          await head.page.setViewportSize(size);
          await head.page.waitForTimeout(150);
        }
        check.findings.push(...await head.page.evaluate(formFindings, SELECTORS));
        const started = performance.now();
        const popups = await inspectPopups(head.page, async index => {
          const shot = `${file}.popup-${index}.png`;
          await themeScreenshot(head.page, theme, join(out, "shots", shot));
          return shot;
        }, includeShell, route);
        if (route === "/deploy" && state.kind === "page" && missedPopups({ ...popups.checked, rows: popups.mainRows }, route))
          popups.findings.push({ rule: "popup-missing", element: route, detail: "no deployment popup rows checked" });
        includeShell = false;
        settles.add("head", place, state.id, takeWaits(head.page));
        const popupMs = Math.round(performance.now() - started);
        count(popups.checked);
        check.findings.push(...popups.findings);
        const entry = { ...state, theme, locale, width, file, popupMs, checked: popups.checked, contrastChecked: contrast?.checked, imageBackgrounds: contrast?.images, findings: check.findings, sizes: check.sizes, errors: [...errors, ...head.errors.splice(0)] };
        for (const error of entry.errors) entry.findings.push({ rule: "console-error", element: "", detail: error });
        if (refStates) {
          // Walk the base build to the same state; one missing there must not
          // use up the states after it.
          let match;
          for (let candidate = await nextRefState(); candidate; candidate = await nextRefState()) {
            if (candidate.id === state.id) { match = candidate; break; }
            if (comesLater(candidate, state)) { pending = candidate; break; }
            await pass(candidate);
          }
          // A page the base build does not have is new: nothing to compare it
          // with. It is listed as not compared, and its own rules still apply.
          if (match && !(await ref.page.evaluate(showsNotFound))) {
            await ref.page.mouse.move(0, 0);
            entry.base = `${file}.base.png`;
            await themeScreenshot(ref.page, theme, join(out, "shots", entry.base));
            const before = await ref.page.evaluate(readStyles);
            entry.styles = compareStyles(before, styles);
            entry.explained = explainedBoxes(entry.styles, before, styles);
            const old = await ref.page.evaluate(controlFindings, SELECTORS);
            entry.findings.push(...compareControls(old.controls, reach.controls).filter((one) => !accepted.has(one.id)));
          }
          // A base state held back for a later head state stays where it is.
          if (!pending) ahead = advance();
        }
        results.push(entry);
        process.stdout.write(`${entry.findings.length ? "✗" : "✓"} ${theme} ${locale} ${width} ${state.id}${entry.findings.length ? `  ${entry.findings.map((f) => f.rule).join(", ")}` : ""}\n`);
      }
      settles.add("head", place, route, takeWaits(head.page));
      // The base build may still be on its way to a state this build does not
      // have. Let that step end before the next page drives the same tab.
      if (refStates) {
        for (let left = await nextRefState(); left; left = await nextRefState()) await pass(left);
        for (const state of passed) {
          const id = `missing-state ${state.id}`;
          if (shown.has(state.id) || accepted.has(id)) continue;
          results.push({ ...state, file: null, base: state.file, theme, locale, width, sizes: {}, errors: [], findings: [{ rule: "missing-state", element: state.id, detail: "opens on the target branch only", id }] });
          process.stdout.write(`✗ ${theme} ${locale} ${width} ${state.id}  missing-state\n`);
        }
      }
    }
    await head.context.close(); if (ref) await ref.context.close();
    return { results, checked };
  });
  const results = walks.flatMap((walk) => walk.results);
  const checked = { controls: 0, pressed: 0, centred: 0, footers: 0, triggers: 0, popups: 0, rows: 0 };
  for (const walk of walks) for (const name of Object.keys(walk.checked)) checked[name] += walk.checked[name];
  // Visual difference against the base build, measured in the browser.
  if (compare) {
    const page = await browser.newPage();
    for (const entry of results.filter((e) => e.base && e.file)) {
      [entry.diff, entry.beyond] = await page.evaluate(async ([a, b, boxes]) => {
        const load = (src) => new Promise((ok, fail) => { const img = new Image(); img.onload = () => ok(img); img.onerror = fail; img.src = src; });
        const [x, y] = await Promise.all([load(a), load(b)]);
        const w = Math.min(x.width, y.width), h = Math.min(x.height, y.height);
        const draw = (img) => { const c = new OffscreenCanvas(w, h); const g = c.getContext("2d"); g.drawImage(img, 0, 0); return g.getImageData(0, 0, w, h).data; };
        const p = draw(x), q = draw(y); let changed = 0, beyond = 0;
        // A shadow or a focus ring reaches a little outside its component's box.
        const known = new Uint8Array(w * h);
        for (const box of boxes) for (let row = Math.max(0, box.y - 4); row < Math.min(h, box.y + box.h + 4); row++) known.fill(1, row * w + Math.min(w, Math.max(0, box.x - 4)), row * w + Math.min(w, Math.max(0, box.x + box.w + 4)));
        for (let i = 0; i < p.length; i += 4) if (Math.abs(p[i] - q[i]) + Math.abs(p[i + 1] - q[i + 1]) + Math.abs(p[i + 2] - q[i + 2]) > 48) { changed++; if (!known[i / 4]) beyond++; }
        return [changed / (w * h), beyond / (w * h)];
      }, [`data:image/png;base64,${readFileSync(join(out, "shots", `${entry.file}.png`)).toString("base64")}`, `data:image/png;base64,${readFileSync(join(out, "shots", entry.base)).toString("base64")}`, entry.explained]);
    }
    await page.close();
  }
  await browser.close();
  const inspected = results.filter(e => e.checked);
  const average = Math.round(inspected.reduce((sum, e) => sum + e.popupMs, 0) / (inspected.length || 1));
  report(results, checked, average, settles.result());
  console.log(`checked ${checked.popups} popups, ${checked.rows} rows, ${average} ms/state`);
  console.log(settles.summary());
  console.log(`looked at ${checked.controls} controls, pressed ${checked.pressed}, ${checked.centred} centred dialogs, ${checked.footers} with a row of buttons`);
  if (compare) {
    const alone = results.filter((e) => e.file && !e.base);
    if (alone.length) console.log(`${alone.length} states were not compared: ${[...new Set(alone.map((e) => e.id))].join(", ")}`);
  }
  // A rule that no longer finds what it is about has not passed.
  if (!checked.pressed || (checked.centred >= 5 && !checked.footers)) throw new Error("the control rules matched nothing; their selectors no longer fit the page");
  if (missedPopups(checked)) throw new Error("the popup rules matched nothing; their selectors no longer fit the page");
  const failing = results.filter((e) => e.findings.length);
  console.log(`\n${results.length} states, ${failing.length} with findings, report: ${join(out, "index.html")}`);
  process.exit(failing.length ? 1 : 0);
}

function report(results, checked, average, settled) {
  const compared = results.filter((e) => e.styles);
  const groups = groupChanges(compared.map((e) => ({ place: `${e.theme} ${e.locale} ${e.width} ${e.id}`, changes: e.styles.changes })));
  if (compared.length) writeFileSync(join(out, "groups.json"), JSON.stringify(groups, null, 1));
  // What needs a look at the picture: something differs outside the components with a listed change.
  for (const e of compared) e.unexplained = e.beyond > 0.001;
  for (const e of results) { delete e.styles; delete e.explained; }
  writeFileSync(join(out, "results.json"), JSON.stringify(results, null, 1));
  writeFileSync(join(out, "settle.json"), JSON.stringify(settled, null, 1));
  const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", "\"": "&quot;" }[c]));
  const changed = results.filter((e) => e.diff != null && e.diff > 0.01).sort((a, b) => b.diff - a.diff);
  const popupShots = e => [...new Map(e.findings.filter(f => f.shot).map(f => [f.shot, f.trigger]))]
    .map(([shot, trigger]) => `<figure><img loading="lazy" src="shots/${esc(shot)}"><figcaption>弹出内容 · ${esc(trigger)}</figcaption></figure>`).join("");
  const row = (e) => `<section><h3>${e.findings.length ? "✗" : "✓"} ${esc(e.theme)} · ${esc(e.locale)} · ${e.width} · ${esc(e.id)}${e.diff != null ? ` · 与目标分支差异 ${(e.diff * 100).toFixed(1)}%` : ""}</h3>
    ${e.findings.length ? `<ul>${e.findings.map((f) => `<li><b>${esc(f.rule)}</b> ${esc(f.element)} — ${esc(f.detail)}${f.id ? `（有意改动时登记：<code>${esc(f.id)}</code>）` : ""}</li>`).join("")}</ul>` : ""}
    ${popupShots(e)}
    <div class="shots">${e.base ? `<figure><img loading="lazy" src="shots/${esc(e.base)}"><figcaption>目标分支</figcaption></figure>` : ""}${e.file ? `<figure><img loading="lazy" src="shots/${esc(e.file)}.png"><figcaption>本分支</figcaption></figure>` : ""}</div></section>`;
  writeFileSync(join(out, "index.html"), `<!doctype html><meta charset="utf-8"><title>UI check</title>
<style>body{font:14px -apple-system,"PingFang SC",sans-serif;margin:24px;color:#00030a}h2{margin-top:32px}section{border-top:1px solid #e5e7eb;padding:12px 0}h3{font-size:14px;margin:0 0 6px}ul{margin:4px 0 8px;color:#a74a00}.shots{display:flex;gap:12px}figure{margin:0;flex:1}img{width:100%;border:1px solid #e5e7eb}figcaption{font-size:12px;color:#555}table{border-collapse:collapse;width:100%}th,td{border:1px solid #e5e7eb;padding:6px 8px;text-align:left}td i{display:inline-block;width:12px;height:12px;border:1px solid #ccc;margin-right:6px;vertical-align:-2px}</style>
<h1>UI check</h1><p>${results.length} 个状态；${results.filter((e) => e.findings.length).length} 个有问题；${changed.length} 个与目标分支有明显差异（需人工确认）。</p>
<p>检查了 ${checked.popups} 个弹出层，共 ${checked.rows} 行，平均每个状态增加 ${average} 毫秒。</p>
<p>等待页面加载 ${settled.waits} 次，${settled.unsettled.length} 次到 ${settled.limitMs / 1000} 秒仍未静止${settled.slowest ? `；其余最慢 ${(settled.slowest.ms / 1000).toFixed(1)} 秒` : ""}。</p>
${settled.unsettled.length ? `<h2>到时限仍未静止的页面</h2><p>这些状态可能在没加载完时就被检查，结果需要人工确认。</p><ul>${settled.unsettled.map((one) => `<li>${esc(describe(one))}</li>`).join("")}</ul>` : ""}
<h2>有问题的状态</h2>${results.filter((e) => e.findings.length).map(row).join("") || "<p>无</p>"}
${compared.length ? `<h2>按组件合并的变化</h2>${groupsHtml(groups, accepted)}<h2>有差异不在上面的变化里，需要看图</h2>${results.filter((e) => e.unexplained).sort((a, b) => b.beyond - a.beyond).map(row).join("") || "<p>无</p>"}` : ""}
<h2>与目标分支有差异的状态</h2>${changed.map(row).join("") || "<p>无</p>"}
<h2>全部状态</h2>${results.filter((e) => !e.findings.length && !changed.includes(e)).map(row).join("")}`);
}

if (!existsSync(join(out))) mkdirSync(out, { recursive: true });
run().catch((error) => { console.error(error); process.exit(2); });
