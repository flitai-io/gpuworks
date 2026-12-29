// Broken pages the rules must report, and sound ones they must leave alone.
// ui-check runs them first, in the browser it is about to use: a rule whose
// selector no longer matches would otherwise pass every page.
import { controlFindings, SELECTORS } from "./control-rules.mjs";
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

export async function checkRules(browser) {
  const page = await browser.newPage({ viewport: { width: 1000, height: 600 } }), wrong = [];
  for (const [what, body, expected] of cases) {
    await page.setContent(`<!doctype html><body style="margin:0"><main class="app-shell">${body}</main>`);
    const found = [...(await page.evaluate(controlFindings, SELECTORS)).findings, ...await page.evaluate(formFindings, SELECTORS)];
    const rules = [...new Set(found.map((one) => one.rule))];
    if (rules.join() !== expected.join()) wrong.push(`${what}: expected ${expected.join(", ") || "nothing"}, got ${found.map((one) => `${one.rule} (${one.detail})`).join(", ") || "nothing"}`);
  }
  await page.close();
  if (wrong.length) throw new Error(`the rules do not work in this browser:\n  ${wrong.join("\n  ")}`);
  return cases.length;
}
