// Broken pages the rules must report, and sound ones they must leave alone.
// ui-check runs them first, in the browser it is about to use: a rule whose
// selector no longer matches would otherwise pass every page.
import { controlFindings, SELECTORS, showsNotFound } from "./control-rules.mjs";
import { inspectPopups } from "./page-states.mjs";
import { popupFindings } from "./popup-rules.mjs";
import { formFindings } from "./form-rules.mjs";

const button = (style = "") => `<button style="width:80px;height:32px;${style}">Save</button>`;
const dialog = (body, style = "") => `<div role="dialog" data-placement="center" style="position:fixed;left:200px;top:40px;width:400px;box-sizing:border-box;overflow:auto;background:#fff;${style}">${body}</div>`;
const footer = (style = "") => `<div class="flex justify-end gap-2 mt-6" style="${style}">${button()}</div>`;
const toast = `<ol style="position:fixed;top:0;left:0;margin:0;padding:0;list-style:none"><li><div role="status" aria-atomic="true" style="width:300px;height:100px;background:#eee">Saved</div></li></ol>`;
const ring = "<style>.ring:focus{outline:none;box-shadow:0 0 0 2px blue}.line:focus{outline:2px solid blue}.around:focus-within{box-shadow:0 0 0 2px blue}</style>";

const overlap = z => `<div style="position:sticky;top:0;z-index:1;height:32px;background:white"></div>
  <button role="switch" style="position:relative;top:-6px;width:40px;height:24px;z-index:${z}"></button>`;
const nameRow = wrap => `<div data-slot="detail-list-value" style="width:160px"><div class="flex" style="display:flex">
  <span style="${wrap}">${"a".repeat(70)}</span><button style="flex:none;width:64px;height:32px">Edit</button></div></div>`;
const cases = [
  ["a name that pushes edit outside the value", nameRow(""), ["clipped-value"]],
  ["a name that wraps beside edit", nameRow("min-width:0;overflow-wrap:anywhere"), []],
  ["a title that scrolls away", dialog('<h2>Title</h2><div style="height:700px"></div>', "max-height:80vh"), ["scrolling-dialog-title"]],
  ["a title above a scrolling body", dialog('<h2>Title</h2><div style="overflow:auto;height:200px"><div style="height:700px"></div></div>'), []],
  ["clipped power", '<div class="node-gpu-table"><table><tr><td><span class="node-gpu-num" style="display:block;overflow:hidden;width:20px;white-space:nowrap">1234 W</span></td></tr></table></div>', ["clipped-value"]],
  ["clipped metric", '<div data-compare-metrics><button role="tab"><span data-label="TTFT P99"><span style="display:block;width:30px;overflow:hidden;white-space:nowrap">TTFT P99</span></span></button></div>', ["clipped-value"]],
  ["clipped model", '<div data-slot="model-selection" style="width:20px;overflow:hidden">LongModel</div>', ["clipped-value"]],
  ["clipped toast", toast.replace("Saved", '<div class="font-semibold" style="width:24px;overflow:hidden">LongMessage</div>'), ["clipped-message"]],
  ["wrapping toast", toast.replace("Saved", '<div class="font-semibold" style="width:48px;overflow-wrap:anywhere">LongMessage</div>'), []],
  ["a switch showing through a sticky bar", overlap(10), ["control-over-bar"]],
  ["a button showing through a sticky bar", overlap(10).replace('role="switch"', ''), ["control-over-bar"]],
  ["a switch behind a sticky bar", overlap(0), []],
  ["a switch belonging to the bar", '<div style="position:sticky;top:0"><button role="switch" style="width:40px;height:24px"></button></div>', []],
  ["an icon stacked above the label", '<button><span><svg width="16" height="16" style="display:block"></svg>Save</span></button>', ["stacked-icon"]],
  ["an inline link icon", '<a href="#"><svg width="16" height="16"></svg>Open</a>', []],
  ["a button in the window", button(), []],
  ["a row link underlined at rest", '<div data-slot="table-cell"><button data-slot="button" style="text-decoration:underline;height:32px">Name</button></div>', ["row-link-underline"]],
  ["a list with one frame", '<div data-slot="table-container" style="border:1px solid">Rows</div>', []],
  ["a list framed twice", '<div style="border:1px solid;padding:16px"><div data-slot="table-container" style="border:1px solid">Rows</div></div>', ["double-frame"]],
  ["a Zeron DataTable in its own frame", '<div data-slot="data-table"><div style="border:1px solid"><div data-slot="table-container">Rows</div></div></div>', []],
  ["a Zeron DataTable framed again", '<div style="border:1px solid;padding:16px"><div data-slot="data-table"><div style="border:1px solid"><div data-slot="table-container">Rows</div></div></div></div>', ["double-frame"]],
  ["a list in a frame with a title", '<section style="border:1px solid;padding:16px"><h2>Keys</h2><div data-slot="table-container" style="border:1px solid">Rows</div></section>', []],
  ["a button past the right edge", button("position:absolute;left:1000px"), ["unreachable-control"]],
  ["a button below a window that does not scroll", `<div style="position:fixed;inset:0">${button("position:absolute;top:900px")}</div>`, ["unreachable-control"]],
  ["a button further down a page that scrolls", `<div style="height:2000px"></div>${button()}`, []],
  ["a button further down a box that scrolls", `<div style="height:100px;overflow:auto"><div style="height:400px"></div>${button()}</div>`, []],
  ["a button in a box that cuts it off", `<div style="width:100px;height:40px;overflow:hidden">${button("margin-left:40px")}</div>`, ["clipped-control"]],
  ["a button its box hides", `<div style="width:100px;height:40px;overflow:hidden">${button("margin-left:90px")}</div>`, ["unreachable-control"]],
  ["a button under an invisible layer", `${button()}<div style="position:absolute;inset:0"></div>`, ["blocked-control"]],
  ["a button under a bar once it is scrolled to", `<div style="position:relative;height:100px;width:200px"><div style="height:100px;overflow:auto"><div style="height:400px"></div>${button()}<div style="height:400px"></div></div><div style="position:absolute;inset:0"></div></div>`, ["blocked-control"]],
  ["a button under a toast", button("position:absolute;left:0;top:0") + toast, []],
  ["a dialog of 80%", dialog(`<div style="height:300px"></div>${footer()}`, "max-height:80vh"), []],
  ["a dialog taller than 80%", dialog(`<div style="height:470px"></div>${footer()}`), ["dialog-too-tall"]],
  ["a dialog that scrolls its buttons away", dialog(`<div style="height:900px"></div>${footer()}`, "max-height:80vh"), ["dialog-button-out-of-view"]],
  ["a dialog that scrolls its buttons away, with a close button after them", dialog(`<div style="height:900px"></div>${footer().replace("mt-6", "mt-2")}<button aria-label="Close" style="position:absolute;top:8px;right:8px;width:24px;height:24px"></button>`, "max-height:80vh"), ["dialog-button-out-of-view"]],
  ["a dialog that keeps its buttons", dialog(`<div style="height:900px"></div>${footer("position:sticky;bottom:0;background:#fff")}`, "max-height:80vh"), []],
  ["one focus mark on a switch", `${ring}<button role="switch" class="ring" style="width:40px;height:24px"></button>`, []],
  ["two focus marks on a switch", `${ring}<div class="around"><button role="switch" class="line" style="width:40px;height:24px"></button></div>`, ["double-focus"]],
  ["two focus marks on a checkbox", `${ring}<div class="around"><input type="checkbox" class="line"></div>`, ["double-focus"]],
  ["two focus marks on a button", `${ring}<div class="around">${button().replace("<button", '<button class="line"')}</div>`, ["double-focus"]],
  ["two focus marks on a text field", `${ring}<div class="around"><input class="line"></div>`, ["double-focus"]],
];

// Setting a page's content keeps its address, about:blank, whose path is "blank".
const empty = (path, { scope = "page", reason = "informational", style = "" } = {}) => `<div data-slot="empty" data-scope="${scope}" data-reason="${reason}" style="${style}"><h2>Title</h2><span><span>Text</span><span>${path}</span></span>${button()}</div>`;
const addresses = [
  ["the page for an unknown address", empty("blank"), true],
  ["a full-page empty state without the address", empty("Nothing here"), false],
  ["an empty list", empty("blank", { scope: "section", reason: "no-data" }), false],
  ["a not-found page that is not shown", empty("blank", { style: "display:none" }), false],
  ["a page with content", button(), false],
];

const list = (body, style = "") => `<div role="listbox" style="width:160px;line-height:20px;${style}">${body}</div>`;
const option = (body, style = "") => `<div role="option" style="${style}">${body}</div>`;
const crowded = option("Name<br>Version<br>Ready", "height:36px");
const scroll = "height:65px;overflow:auto";
const popupCases = [
  ["three lines in a fixed row", list(crowded + option("Next")), ["option-overflow", "option-overlap"], 2],
  ["unclipped long text", list(option("Model".repeat(12))), ["option-overflow"], 1],
  ["overlapping menu rows", '<div role="menu"><div role="menuitemradio">First</div><div role="menuitemcheckbox" style="margin-top:-10px">Second</div></div>', ["option-overlap"], 2],
  ["menu within a pixel", '<div role="menu" style="position:fixed;right:-1px"><div role="menuitem">More</div></div>', [], 1],
  ["menu past the window", '<div role="menu" style="position:fixed;right:-20px"><div role="menuitem">More</div></div>', ["popup-off-window"], 1],
  ["ancestor clips overflow", list(`<div style="overflow:hidden;height:36px">${crowded}</div>` + option("Next")), ["option-clipped"], 2],
  ["same row collision", list(option('<span>Model</span><span style="position:relative;left:-20px">Version</span>')), ["option-overlap"], 1],
  ["ellipsis", list(option(`<div style="white-space:nowrap;text-overflow:ellipsis;overflow:hidden">${"Model".repeat(12)}</div>`)), [], 1],
  ["two lines, badge and group heading", list(`<div role="group"><div>Group</div>${option("Name <span>Badge</span><br>Version")}</div>`), [], 1],
  ["clipped by row", list(option("One<br>Two<br>Three", "height:36px;overflow:hidden") + option("Next")), ["option-clipped"], 2],
  ["vertical cut inside option", list(option('<div style="height:26px;overflow:hidden">Name<br>Version</div>')), ["option-clipped"], 1],
  ["badge pushed past ellipsis", list(option(`<div style="white-space:nowrap;text-overflow:ellipsis;overflow:hidden">${"Model".repeat(12)}<span style="display:inline-flex">Recommended</span></div>`)), ["option-clipped"], 1],
  ["inline detail pushed out", list(option(`<div style="white-space:nowrap;text-overflow:ellipsis;overflow:hidden">${"Model".repeat(12)}<span>Detail</span></div>`)), ["option-clipped"], 1],
  ["badge after truncated name", list(option(`<div style="display:flex"><span style="white-space:nowrap;text-overflow:ellipsis;overflow:hidden">${"Model".repeat(12)}</span><span>Badge</span></div>`)), [], 1],
  ["checkbox rows in a popover", '<div data-slot="popover-content"><div data-slot="checkbox-group" style="width:160px;line-height:20px"><div data-slot="checkbox-group-item" style="height:28px">Node<br>name</div><div data-slot="checkbox-group-item">Next</div></div></div>', ["option-overflow", "option-overlap"], 2],
  ["scrolling list", list(option("Name").repeat(12), scroll), [], 12],
  ["overflow near the end", list(option("Name").repeat(12) + crowded + option("Next"), scroll), ["option-overflow", "option-overlap"], 14],
];

export async function checkRules(browser) {
  const page = await browser.newPage({ viewport: { width: 1000, height: 600 } }), wrong = [];
  for (const [what, body, expected] of cases) {
    await page.setContent(`<!doctype html><body style="margin:0"><main class="app-shell">${body}</main>`);
    const found = [...(await page.evaluate(controlFindings, SELECTORS)).findings, ...await page.evaluate(formFindings, SELECTORS)];
    const rules = [...new Set(found.map((one) => one.rule))];
    if (rules.join() !== expected.join()) wrong.push(`${what}: expected ${expected.join(", ") || "nothing"}, got ${found.map((one) => `${one.rule} (${one.detail})`).join(", ") || "nothing"}`);
  }
  for (const [what, body, expected] of addresses) {
    await page.setContent(`<!doctype html><body>${body}`);
    if (await page.evaluate(showsNotFound) !== expected) wrong.push(`${what}: ${expected ? "not " : ""}taken for the not-found page`);
  }
  for (const [what, body, expected, rows] of popupCases) {
    await page.setContent(`<!doctype html><body>${body}`);
    const popup = page.locator("[role=listbox], [role=menu], [data-slot=checkbox-group]");
    const before = await popup.evaluate(el => { el.scrollTop = 13; return el.scrollTop; });
    const { findings, checked } = await page.evaluate(popupFindings);
    const rules = [...new Set(findings.map(one => one.rule))];
    if (rules.sort().join() !== expected.sort().join()) wrong.push(`${what}: expected ${expected.join() || "nothing"}, got ${rules.join() || "nothing"}`);
    if (checked.popups !== 1 || checked.rows !== rows) wrong.push(`${what}: checked ${checked.popups} popups and ${checked.rows} of ${rows} rows`);
    if (await popup.evaluate(el => el.scrollTop) !== before) wrong.push(`${what}: scroll position changed`);
  }
  const more = '<button aria-haspopup="menu">More</button>';
  await page.setContent(`<!doctype html><main><input role="combobox"><button data-slot="select-trigger">Select</button>
    <button disabled aria-haspopup="menu">Disabled</button><button>Save</button>
    <div style="height:800px"></div><table><tr><td>${more}</td></tr><tr><td>${more}</td></tr></table></main>
    <div role="listbox" hidden style="position:fixed;left:10px;top:100px;line-height:20px">${crowded}</div>
    <div role="menu" hidden style="position:fixed;left:10px;top:100px"><div role="menuitem">Delete</div></div>`);
  await page.evaluate(() => {
    document.body.onclick = event => {
      const el = event.target;
      el.dataset.clicked = String(1 + Number(el.dataset.clicked || 0));
      document.querySelector(el.matches("[aria-haspopup=menu]") ? "[role=menu]" : "[role=listbox]").hidden = false;
    };
    document.onkeydown = event => {
      if (event.key === "Escape") document.querySelectorAll("[role=menu], [role=listbox]").forEach(el => { el.hidden = true; });
    };
  });
  let shots = 0;
  const walk = await inspectPopups(page, async () => {
    if (await page.getByRole("listbox").isVisible()) shots++;
  });
  const clicked = await page.locator("input, button, [role=option], [role=menuitem]").evaluateAll(els => els.map(el => Number(el.dataset.clicked || 0)));
  if (clicked.join() !== "1,1,0,0,1,0,0,0") wrong.push(`popup triggers: unexpected clicks ${clicked.join()}`);
  if (walk.checked.popups !== 3 || walk.checked.rows !== 3 || shots !== 2 || walk.findings.map(f => f.rule).join() !== "option-overflow,option-overflow")
    wrong.push(`popup walk: ${JSON.stringify(walk)}, ${shots} open shots`);
  if (await page.evaluate(() => scrollY !== 0)) wrong.push("popup walk left the page scrolled");
  if (await page.locator("[role=menu]:visible, [role=listbox]:visible").count()) wrong.push("popup walk left a popup open");
  await page.setContent(`<!doctype html><header class="app-header">${more}</header><aside>${more}</aside>
    <main>${more}<button id="stale" aria-haspopup="menu">Old row</button></main>${more}
    <div role="menu" hidden><div role="menuitem">Choice</div></div>`);
  await page.evaluate(() => {
    const menu = document.querySelector("[role=menu]");
    document.body.onclick = event => {
      document.querySelector("#stale")?.remove();
      menu.hidden = false;
      event.target.dataset.opens = Number(event.target.dataset.opens || 0) + 1;
    };
    document.onkeydown = event => { if (event.key === "Escape") menu.hidden = true; };
  });
  const first = await inspectPopups(page, () => {}, true);
  const next = await inspectPopups(page, () => {});
  const opens = await page.locator("button").evaluateAll(els => els.map(el => Number(el.dataset.opens || 0)));
  if (opens.join() !== "1,1,2,0" || first.checked.triggers !== 3 || next.checked.triggers !== 1 || first.findings.length || next.findings.length)
    wrong.push(`shell and detached triggers: opens ${opens}, findings ${[...first.findings, ...next.findings].map(f => f.rule)}`);

  await page.setContent(`<!doctype html><main><div role="dialog"><div><input role="combobox"></div></div></main>
    <div role="listbox" hidden style="min-height:20px"></div>`);
  await page.evaluate(html => {
    const input = document.querySelector("input"), panel = document.querySelector("[role=listbox]");
    input.onclick = () => {
      input.setAttribute("aria-expanded", "true");
      input.parentElement.setAttribute("aria-busy", "true");
      panel.hidden = false;
      requestAnimationFrame(() => requestAnimationFrame(() => {
        input.setAttribute("aria-busy", "true");
        input.parentElement.removeAttribute("aria-busy");
        requestAnimationFrame(() => requestAnimationFrame(() => {
          panel.innerHTML = html;
          input.removeAttribute("aria-busy");
        }));
      }));
    };
    document.onkeydown = event => {
      if (event.key !== "Escape") return;
      if (panel.hidden) document.querySelector("[role=dialog]").hidden = true;
      panel.hidden = true;
      input.setAttribute("aria-expanded", "false");
    };
  }, crowded);
  const loaded = await inspectPopups(page, () => {});
  if (loaded.checked.rows !== 1 || loaded.findings[0]?.rule !== "option-overflow") wrong.push("did not wait for the busy field");
  await page.evaluate(html => {
    document.querySelector("input").onclick = event => {
      event.target.setAttribute("aria-expanded", "true");
      const panel = document.querySelector("[role=listbox]");
      panel.innerHTML = html;
      panel.hidden = false;
    };
  }, crowded);
  await inspectPopups(page, () => page.evaluate(() => {
    // The list closes itself before the trigger's ARIA state catches up.
    document.querySelector("[role=listbox]").hidden = true;
  }));
  if (!await page.getByRole("dialog").isVisible()) wrong.push("Escape dismissed the outer dialog");
  await page.evaluate(() => {
    document.querySelector("input").setAttribute("aria-expanded", "false");
    document.addEventListener("keydown", event => {
      if (event.key === "Escape") document.querySelector("[role=dialog]").remove();
    }, { once: true });
  });
  const dismissed = await inspectPopups(page, () => "close.png");
  if (!dismissed.findings.some(f => f.rule === "popup-close" && f.shot === "close.png" && f.detail.includes("dialog")))
    wrong.push("did not report Escape closing the enclosing dialog");
  const header = `<th>${more}</th>`;
  await page.setContent(`<!doctype html><main>
    <table><thead><tr>${header.repeat(3)}</tr></thead></table>
    <table><thead><tr>${header}</tr></thead></table>
    <table><thead><tr><th style="position:relative">${more}<div style="position:absolute;inset:0"><div style="position:sticky;height:100%"></div></div></th></tr></thead></table>
    ${more}</main><div role="menu" hidden><div role="menuitem">Sort</div></div>`);
  await page.evaluate(() => {
    const menu = document.querySelector("[role=menu]");
    document.body.onclick = () => { menu.hidden = false; };
    document.onkeydown = event => { if (event.key === "Escape") menu.hidden = true; };
  });
  const tables = await inspectPopups(page, () => {}, false, "/nodes");
  await page.locator("main").evaluate((main, html) => main.insertAdjacentHTML("beforeend", html), more);
  const expanded = await inspectPopups(page, () => {}, false, "/nodes");
  if (tables.checked.rows !== 3 || expanded.checked.rows !== 1 || tables.findings.length || expanded.findings.length)
    wrong.push(`expected one reachable sort menu per table and only the new trigger on revisit, got ${tables.checked.rows}, ${expanded.checked.rows} and ${tables.findings.length + expanded.findings.length} errors`);

  // Every column filter is opened, not one per table: each has options of its own.
  const filter = '<button aria-haspopup="dialog">Filter</button>';
  await page.setContent(`<!doctype html><main>${filter}<table><thead><tr><th>${more}${filter}</th><th>${filter}</th></tr></thead></table></main>
    <div role="menu" hidden><div role="menuitem">Sort</div></div>
    <div role="dialog" data-slot="popover-content" hidden style="position:fixed;left:10px;top:100px;width:160px;line-height:20px">
      <div data-slot="checkbox-group"><div data-slot="checkbox-group-item" style="height:28px">Node<br>name</div></div></div>`);
  await page.evaluate(() => {
    document.body.onclick = ({ target }) => {
      target.dataset.opens = Number(target.dataset.opens || 0) + 1;
      document.querySelector(target.matches("[aria-haspopup=menu]") ? "[role=menu]" : "[role=dialog]").hidden = false;
    };
    document.onkeydown = event => {
      if (event.key === "Escape") document.querySelectorAll("[role=menu], [role=dialog]").forEach(el => { el.hidden = true; });
    };
  });
  const filters = await inspectPopups(page, () => {}, false, "/gpus");
  const filterOpens = await page.locator("button").evaluateAll(els => els.map(el => Number(el.dataset.opens || 0)));
  if (filterOpens.join() !== "0,1,1,1" || filters.checked.popups !== 3 || filters.checked.rows !== 3 || filters.findings.map(f => f.rule).join() !== "option-overflow,option-overflow")
    wrong.push(`column filters: opens ${filterOpens}, ${JSON.stringify(filters)}`);

  for (const delayed of [true, false]) {
    await page.setContent(`<!doctype html><main><input role="combobox" aria-expanded="false" aria-controls="own"></main>
      <div role="listbox">${option("Other")}</div><div data-slot="combobox-content" hidden>
      <span role="status"><i class="animate-spin"></i>Loading</span><div id="own" role="listbox"></div></div>`);
    await page.evaluate(([delayed, html]) => {
      const input = document.querySelector("input"), panel = document.querySelector("#own");
      const later = fn => requestAnimationFrame(() => requestAnimationFrame(fn));
      const open = () => {
        input.setAttribute("aria-expanded", "true");
        panel.parentElement.hidden = false;
        later(() => later(() => {
          panel.previousElementSibling.remove();
          panel.innerHTML = html;
        }));
      };
      input.onclick = () => delayed ? later(open) : open();
      document.onkeydown = event => {
        if (event.key === "Escape") {
          input.setAttribute("aria-expanded", "false");
          panel.parentElement.hidden = true;
        }
      };
    }, [delayed, crowded]);
    const result = await inspectPopups(page, () => {});
    if (result.checked.rows !== 1 || result.checked.popups !== 1 || result.findings.map(f => f.rule).join() !== "option-overflow")
      wrong.push(`${delayed ? "delayed input" : "spinner"}: expected only the loaded list, got ${JSON.stringify(result)}`);
  }
  await page.setContent(`<!doctype html><main>
    <input role="combobox" aria-label="Model" aria-autocomplete="list" aria-expanded="false">
    <input role="combobox" aria-label="Image" aria-autocomplete="none" aria-expanded="false">
    <input role="combobox" aria-label="Tags" aria-autocomplete="list" aria-expanded="false"
      onclick="this.dataset.noSuggestions = 'true'">
  </main>`);
  const closed = await inspectPopups(page, () => "closed.png");
  const failures = closed.findings.filter(f => f.rule === "popup-open").map(f => f.trigger);
  if (closed.checked.triggers !== 3 || closed.findings.length !== 2 || failures.join() !== "Model,Image")
    wrong.push(`only free text without suggestions can stay closed: ${JSON.stringify(closed)}`);
  await page.close();
  if (wrong.length) throw new Error(`the rules do not work in this browser:\n  ${wrong.join("\n  ")}`);
  return cases.length + addresses.length + popupCases.length + 9;
}
