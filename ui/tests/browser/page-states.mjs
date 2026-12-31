import { popupFindings } from "./popup-rules.mjs";
import { watchSharedWorkerScripts } from "./shared-worker-idle.mjs";

// Playwright's "networkidle" never arrives on a page that listens for live
// changes: the request for the SharedWorker script that carries the stream is
// reported as started and never as finished, so each such state waited out the
// whole timeout. Count the requests a page still waits for here instead, and
// leave out the ones that do not come back.
const tracked = new WeakMap();
const quietFor = 500, domQuietFor = 300;
export const settleWithin = 8000;

// track starts counting a page's requests. Call it before the first
// navigation; settle calls it too, for a page that was not registered.
export function track(page) {
  let net = tracked.get(page);
  if (net) return net;
  net = { open: new Set(), changed: Date.now(), waits: [] };
  const touch = () => { net.changed = Date.now(); };
  page.on("request", (request) => {
    if (["eventsource", "websocket"].includes(request.resourceType())) return;
    net.open.add(request); touch();
  });
  page.on("response", (response) => {
    if (!net.open.has(response.request())) return;
    // A stream read through fetch stays open for as long as the page does.
    if ((response.headers()["content-type"] ?? "").includes("text/event-stream")) net.open.delete(response.request());
    touch();
  });
  const end = (request) => { if (net.open.delete(request)) touch(); };
  page.on("requestfinished", end); page.on("requestfailed", end);
  tracked.set(page, net);
  return net;
}

export async function observePageNetwork(page) {
  const net = track(page);
  net.reconcileWorkerScripts = await watchSharedWorkerScripts(page, net.open, () => { net.changed = Date.now(); });
}

function hasPendingRequests(net) {
  net.reconcileWorkerScripts?.();
  return net.open.size > 0;
}

// What the page still did when the wait ran out. Paths only: a query can hold a token.
function stillBusy(net, now) {
  if (hasPendingRequests(net)) {
    const requests = [...net.open].map((request) => {
      let path = request.url();
      try { path = new URL(path).pathname; } catch { path = path.split(/[?#]/)[0]; }
      return `${request.method()} ${path}`;
    });
    return { reason: "requests", requests: [...new Set(requests)].slice(0, 5) };
  }
  return { reason: now - net.changed < quietFor ? "new-requests" : "page-changing", requests: [] };
}

// takeWaits hands over the page's waits since the last call: how long each took
// and, for one that ran out before the page came to rest, what it was busy with.
export function takeWaits(page) {
  return track(page).waits.splice(0);
}

// domQuiet resolves in the page once nothing in the document has changed for
// quietMs (true), or after capMs (false). A response is followed by a render,
// and a render can mount a part that asks for more, so the network alone does
// not say the page has stopped.
const domQuiet = ([quietMs, capMs]) => new Promise((resolve) => {
  let timer;
  const done = (quiet) => { observer.disconnect(); clearTimeout(timer); clearTimeout(cap); resolve(quiet); };
  const observer = new MutationObserver(() => { clearTimeout(timer); timer = setTimeout(done, quietMs, true); });
  observer.observe(document.documentElement, { subtree: true, childList: true, attributes: true, characterData: true });
  timer = setTimeout(done, quietMs, true);
  const cap = setTimeout(done, capMs, false);
});

// settle returns once the page waits for no request, has asked for nothing
// new for quietFor (counted from the call, so that a click's own requests are
// seen) and has then stopped changing, or after settleWithin at the latest. A
// wait that ran out is not a fault by itself, but the state looked at next may
// be half loaded, so it is kept for takeWaits.
export async function settle(page) {
  const net = track(page);
  const start = Date.now();
  const left = () => settleWithin - (Date.now() - start);
  let rested = false;
  while (left() > 0) {
    const now = Date.now();
    if (hasPendingRequests(net) || now - Math.max(net.changed, start) < quietFor) { await page.waitForTimeout(50); continue; }
    const seen = net.changed;
    // A navigation under way replaces the document the observer runs in: that
    // says nothing about the new document, so look again.
    const quiet = await page.evaluate(domQuiet, [domQuietFor, Math.max(left(), 0)]).catch(() => null);
    if (quiet === null) { await page.waitForTimeout(50); continue; }
    if (quiet === true && net.changed === seen && !hasPendingRequests(net)) { rested = true; break; }
  }
  const now = Date.now();
  net.waits.push({ ms: now - start, ...(rested ? {} : stillBusy(net, now)) });
  await page.waitForTimeout(500);
}

const openDialog = (page) => page.locator("[role=dialog]:visible, [role=alertdialog]:visible");
async function closeAll(page) {
  for (let i = 0; i < 3 && await openDialog(page).count(); i++) { await page.keyboard.press("Escape"); await page.waitForTimeout(400); }
}

// A table row that opens in place, on its own: the first two, since a list may
// hold rows of different kinds (a cloud account and a cluster). A row's menu
// button is collapsed too, but says it has a popup.
async function* expandedRows(page, scope, id) {
  const closed = scope.locator("tbody tr button[aria-expanded=false]:not([aria-haspopup]):visible");
  for (let i = 0; i < Math.min(await closed.count(), 2); i++) {
    const button = await closed.nth(i).elementHandle();
    await button.click().catch(() => {}); await settle(page);
    if (await button.getAttribute("aria-expanded") !== "true") continue;
    yield { id: `${id} · expanded row ${i + 1}`, kind: "expanded-row" };
    await button.click().catch(() => {}); await settle(page);
  }
}

// Visit both full-page and drawer details before returning for header actions.
export async function* states(page, origin, route) {
  await page.goto(origin + route); await settle(page);
  yield { id: route, kind: "page" };
  yield* expandedRows(page, page.locator("main"), route);
  const back = async () => { if (new URL(page.url()).pathname !== route) { await page.goto(origin + route); await settle(page); } };
  const link = page.locator("tbody tr td a, td.resource-table-name button[data-slot=button]").first();
  if (await link.count()) {
    await link.click().catch(() => {}); await settle(page);
    if (await openDialog(page).count()) {
      yield { id: `${route} · detail`, kind: "drawer" };
      yield* expandedRows(page, openDialog(page).last(), `${route} · detail`);
      const tabs = openDialog(page).last().locator("[role=tab]");
      for (let i = 1; i < Math.min(await tabs.count(), 8); i++) {
        // A visited tab's panel stays mounted, so its own tabs (a chart's time
        // ranges) are still counted; a click on a hidden one waits 30 s.
        if (!await tabs.nth(i).isVisible()) continue;
        // Without its count badge ("GPUs 8"), which differs between builds and data.
        const label = (await tabs.nth(i).innerText()).trim().split("\n")[0].replace(/\s*\d+$/, "");
        await tabs.nth(i).click().catch(() => {}); await settle(page);
        yield { id: `${route} · detail · ${label}`, kind: "drawer-tab" };
        yield* expandedRows(page, openDialog(page).last(), `${route} · detail · ${label}`);
      }
      await closeAll(page);
    } else if (new URL(page.url()).pathname !== new URL(origin + route).pathname) {
      yield { id: `${route} · detail`, kind: "detail-page" };
    }
    await back();
  }
  const header = page.locator(".page-header [data-slot=page-actions] button, .page-header-extra button");
  for (let i = 0; i < Math.min(await header.count(), 4); i++) {
    const button = header.nth(i);
    const label = ((await button.innerText().catch(() => "")) || (await button.getAttribute("aria-label")) || "").trim();
    if (!label || await button.isDisabled() || /刷新|refresh|删除|delete|停止|stop|退出|log ?out/i.test(label)) continue;
    await button.click().catch(() => {}); await settle(page);
    if (await openDialog(page).count()) { yield { id: `${route} · ${label}`, kind: "dialog" }; await closeAll(page); }
    await back();
  }
}

// login signs in through the page, as a person does.
export async function login(page, origin, user, password) {
  await page.goto(`${origin}/login`);
  await page.locator("input").first().waitFor();
  await page.locator("input:not([type=password])").first().fill(user);
  await page.locator("input[type=password]").fill(password);
  await page.keyboard.press("Enter");
  await page.waitForURL((url) => !url.pathname.startsWith("/login"), { timeout: 20000 });
}

const triggerSelector = [
  "input[role=combobox]", "button[role=combobox]", "button[data-slot=select-trigger]",
  "button[aria-haspopup=menu]", "[role=button][aria-haspopup=menu]",
  // A column filter (ui-kit/ColumnFilter) is a popover. Elsewhere such a button opens a dialog.
  "thead th button[aria-haspopup=dialog]",
].join(", ");
const popupSelector = "[role=listbox], [role=menu], [data-slot=combobox-content], [data-slot=popover-content]";

// Keep the elements themselves: a re-render must not retarget a click by index.
function popupTriggers([selector, includeShell, route]) {
  // A route navigation replaces the document. Drawers and expanded rows keep it.
  if (route && document.popupWalk?.route !== route) document.popupWalk = { route, seen: new WeakSet() };
  const visited = route ? document.popupWalk.seen : new WeakSet();
  const visible = el => {
    const { width, height } = el.getBoundingClientRect();
    return width > 0 && height > 0 && el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true });
  };
  const dialog = [...document.querySelectorAll("[role=dialog], [role=alertdialog]")].filter(visible).at(-1);
  const scope = includeShell ? "main, .app-header, aside" : "main";
  const seen = new Map();
  return [...document.querySelectorAll(selector)].filter(el => {
    if (dialog ? !dialog.contains(el) : !el.closest(scope)) return false;
    if (!visible(el) || el.matches(":disabled, [readonly], [aria-readonly=true], [aria-expanded=true], [href]") ||
        el.closest("[inert], [aria-disabled=true], [aria-hidden=true], [role=menu], [role=listbox]") ||
        (el.form && el.type !== "button" && el.tagName === "BUTTON")) return false;
    // Settings search mounts results only after a query, and has no dropdown button.
    const field = el.closest("[data-slot=combobox-input]");
    if (field && !field.querySelector("[data-slot=combobox-input-trigger]") && !el.value) return false;
    const header = el.closest("thead th");
    const keyElement = header && el.matches("[aria-haspopup=menu]") ? header.closest("table") : el;
    if (visited.has(keyElement)) return false;
    if (header) {
      const positions = [];
      for (let a = el.parentElement; a; a = a.parentElement) positions.push([a, a.scrollLeft, a.scrollTop]);
      el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
      const box = el.getBoundingClientRect();
      const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
      for (const [a, x, y] of positions) {
        if (a.scrollLeft !== x || a.scrollTop !== y) a.scrollTo({ left: x, top: y, behavior: "instant" });
      }
      if (hit && !el.contains(hit)) {
        for (let a = hit; a?.closest("table"); a = a.parentElement) {
          if (getComputedStyle(a).position === "sticky") return false;
        }
      }
    }
    const cell = el.closest("tbody td");
    if (!cell) {
      visited.add(keyElement);
      return true;
    }
    const table = cell.closest("table");
    if (!seen.has(table)) seen.set(table, new Set());
    const key = [cell.cellIndex, [...cell.querySelectorAll(selector)].indexOf(el), el.role, el.getAttribute("aria-haspopup")].join("/");
    if (seen.get(table).has(key)) return false;
    seen.get(table).add(key);
    visited.add(el);
    return true;
  });
}

// Ignore panels which were already open when this control was clicked.
function popupReady([trigger, selector, previous]) {
  if (!trigger.isConnected) return true;
  if (trigger.closest("[aria-busy=true]")) return false;
  const ids = trigger.getAttribute("aria-controls")?.split(/\s+/).filter(Boolean);
  const panels = ids?.length ? ids.map(id => document.getElementById(id)) : document.querySelectorAll(selector);
  for (const panel of panels) {
    if (!panel || previous.has(panel)) continue;
    if (!ids?.length && panel.hasAttribute("aria-labelledby") && trigger.id &&
        panel.getAttribute("aria-labelledby").split(/\s+/).some(id => document.getElementById(id)?.matches("[aria-haspopup]") && id !== trigger.id)) continue;
    const surface = panel.closest("[data-slot=combobox-content]") ?? panel;
    if (!surface.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) || !surface.getBoundingClientRect().height) continue;
    if (surface.closest("[data-starting-style], [aria-busy=true]") ||
        surface.querySelector('[aria-busy=true], [role=progressbar], [role=status] [class*="animate-spin"]')) continue;
    let moving = false;
    for (let a = surface; a && a !== document.body; a = a.parentElement) {
      if (a.getAnimations().some(anim => anim.playState === "running" && anim.effect.getTiming().iterations !== Infinity)) moving = true;
    }
    if (!moving) return surface;
  }
  return false;
}

export function missedPopups(checked, route) {
  return (route === "/deploy" || checked.triggers > 0) && (!checked.popups || !checked.rows);
}

export async function inspectPopups(page, screenshot, includeShell = false, route) {
  const findings = [], checked = { triggers: 0, popups: 0, rows: 0 };
  let mainRows = 0;
  const triggers = await page.evaluateHandle(popupTriggers, [triggerSelector, includeShell, route]);
  const handles = await triggers.getProperties();
  handles.delete("length");
  const dialog = await triggers.evaluateHandle(els => els[0]?.closest("[role=dialog], [role=alertdialog]"));
  // A real click can scroll both the page and a drawer before the next state.
  const restore = await triggers.evaluateHandle(els => {
    const positions = new Map();
    for (const el of els) {
      for (let a = el.parentElement; a && !positions.has(a); a = a.parentElement)
        positions.set(a, { left: a.scrollLeft, top: a.scrollTop, behavior: "instant" });
    }
    return () => {
      for (const [el, pos] of positions) if (el.scrollTop !== pos.top || el.scrollLeft !== pos.left) el.scrollTo(pos);
    };
  });
  try {
    for (const [index, trigger] of handles) {
      const info = await trigger.evaluate(el => el.isConnected && ({
        name: el.getAttribute("aria-label") || el.placeholder || el.innerText.trim() || el.role || el.tagName,
        input: el.tagName === "INPUT", main: !!el.closest("main"),
      }));
      if (!info) continue;
      const { name } = info;
      const start = findings.length;
      let stage = "open", surface;
      const previous = await page.evaluateHandle(selector => new Set([...document.querySelectorAll(selector)]
        .filter(el => el.getBoundingClientRect().height && el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }))), popupSelector);
      try {
        await trigger.click({ timeout: 5000 });
        // Free-text fields can stay closed. Wait for click-driven requests and rendering first.
        if (info.input && await trigger.evaluate(el => el.matches('input[aria-expanded=false]:not([aria-controls])'))) {
          await settle(page);
          if (!hasPendingRequests(track(page)) && await trigger.evaluate((el, [panels, old]) =>
            el.matches('input[aria-expanded=false]:not([aria-controls])') && !el.closest("[aria-busy=true]") &&
            ![...document.querySelectorAll(panels)].some(p => !old.has(p) && p.getBoundingClientRect().height),
          [popupSelector, previous])) {
            if (await trigger.getAttribute("data-no-suggestions") !== "true")
              throw new Error("combobox stayed closed after click");
            checked.triggers++;
            continue;
          }
        }
        surface = await page.waitForFunction(popupReady, [trigger, popupSelector, previous], { timeout: 5000 });
        if (!await trigger.evaluate(el => el.isConnected)) continue;
        stage = "check";
        const result = await page.evaluate(popupFindings, surface);
        checked.popups += result.checked.popups;
        checked.rows += result.checked.rows;
        if (info.main) mainRows += result.checked.rows;
        findings.push(...result.findings);
      } catch (error) {
        if (!await trigger.evaluate(el => el.isConnected)) continue;
        findings.push({ rule: `popup-${stage}`, element: name, detail: error.message.split("\n")[0] });
      } finally {
        await previous.dispose();
      }
      checked.triggers++;
      if (findings.length > start) {
        const shot = await screenshot(Number(index) + 1);
        for (const finding of findings.slice(start)) Object.assign(finding, { shot, trigger: name });
      }
      // A stale expanded flag alone must not send Escape to the enclosing dialog.
      const open = surface && await surface.evaluate(el => el.isConnected && el.getBoundingClientRect().height &&
        el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }));
      if (open) {
        await page.keyboard.press("Escape");
        let detail;
        try {
          await page.waitForFunction(([el, panel]) => (!el.isConnected || el.getAttribute("aria-expanded") !== "true") &&
            (!panel.isConnected || !panel.getBoundingClientRect().height || getComputedStyle(panel).visibility === "hidden"),
          [trigger, surface], { timeout: 5000 });
        } catch {
          detail = "still open after Escape";
        }
        if (await dialog.evaluate(el => el && (!el.isConnected || el.hasAttribute("data-closed") ||
            !el.getBoundingClientRect().height || !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }))))
          detail = "Escape closed the enclosing dialog";
        if (detail) {
          const shot = await screenshot(`${Number(index) + 1}-close`);
          findings.push({ rule: "popup-close", element: name, detail, trigger: name, shot });
          await surface.dispose();
          break;
        }
      }
      await surface?.dispose();
    }
  } finally {
    await restore.evaluate(reset => reset());
    await Promise.all([restore, dialog, triggers, ...handles.values()].map(handle => handle.dispose()));
  }
  return { findings, checked, mainRows };
}
