// Rules for whether a person can reach and press what a state offers: a button
// outside the window or cut off by its container, one that something covers,
// and a dialog whose buttons left the window. Also compares the controls of two
// builds: one that is gone, or that became too small to press.

// What floats over a page for a moment and may cover it. A toast has no
// data-slot; it is the announced box in the toaster's list (components/ui/toast.tsx).
const toast = "ol [aria-atomic=true]:is([role=alert], [role=status])";
/** Passed to every rule that runs in the page. */
export const SELECTORS = {
  transient: `[role=tooltip], [data-slot=popover-content], ${toast}`,
  dialogs: `[role=dialog], [role=alertdialog]`,
  centred: `[data-placement=center]`,
  footers: `[data-slot=dialog-footer]`,
  fields: "[role=combobox], [data-slot=input-group]",
};

// Self-contained so Playwright can serialize it. Returns the findings, how much
// was looked at (a rule that matched nothing has not passed), and the controls.
export function controlFindings({ transient, dialogs: dialogSelector, centred: centredSelector, footers: footerSelector, fields }) {
  const visible = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.visibility !== "hidden" && Number(s.opacity) > 0.05; };
  const dialogs = [...document.querySelectorAll(dialogSelector)].filter(visible);
  const root = dialogs.at(-1) ?? document.querySelector(".app-shell") ?? document.body;
  const label = (el) => (el.getAttribute("aria-label") || el.innerText || el.getAttribute("title") || el.getAttribute("placeholder") || "").trim().replace(/\s+/g, " ").slice(0, 60);
  const describe = (el) => `${el.tagName.toLowerCase()}${typeof el.className === "string" && el.className ? "." + el.className.trim().split(/\s+/).slice(0, 2).join(".") : ""} "${label(el)}"`;
  const findings = [];
  const add = (rule, el, detail) => { const r = el.getBoundingClientRect(); findings.push({ rule, element: describe(el), detail, box: { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) } }); };
  const inTable = (el) => { for (let a = el; a && a !== document.body; a = a.parentElement) if (getComputedStyle(a).position === "sticky" && a.closest("table")) return true; return false; };

  // How much of the control no amount of scrolling brings into the window, in px.
  // Along an axis that scrolls, what matters from there on is the scrolling box.
  const lost = (el) => {
    const r = el.getBoundingClientRect(), hidden = { x: 0, y: 0 };
    const now = { x: [r.left, r.right], y: [r.top, r.bottom] };
    const cut = (axis, from, to) => {
      const [a, b] = now[axis], left = Math.max(a, from), right = Math.min(b, to);
      hidden[axis] += Math.min(b - a, b - a - Math.max(0, right - left));
      now[axis] = [left, Math.max(left, right)];
    };
    let fixed = getComputedStyle(el).position === "fixed";
    for (let a = el.parentElement; a && a !== document.documentElement && a !== document.body && !fixed; a = a.parentElement) {
      const s = getComputedStyle(a), b = a.getBoundingClientRect();
      for (const [axis, overflow, from, to, room] of [["x", s.overflowX, b.left, b.right, a.scrollWidth - a.clientWidth], ["y", s.overflowY, b.top, b.bottom, a.scrollHeight - a.clientHeight]]) {
        if (overflow === "visible") continue;
        // The start edge scrolls back only as far as it has been scrolled.
        const back = axis === "x" ? Math.abs(a.scrollLeft) : a.scrollTop;
        if (/auto|scroll/.test(overflow) && room > 0 && now[axis][0] >= from - back - 1) now[axis] = [from, to];
        else cut(axis, from, to);
      }
      fixed = s.position === "fixed";
    }
    const page = document.scrollingElement, s = getComputedStyle(page), down = !fixed && page.scrollHeight > innerHeight + 1 && s.overflowY !== "hidden";
    // Sideways page scrolling is a fault of its own; what sits there counts as outside.
    cut("x", 0, innerWidth);
    if (!down) cut("y", 0, innerHeight);
    return { x: hidden.x, y: hidden.y, w: r.width, h: r.height };
  };

  const controls = [...root.querySelectorAll("button, a[href], [role=button], [role=tab], [role=switch], [role=checkbox], [role=radio], [role=combobox], input:not([type=hidden]), textarea")].filter((el) => {
    const r = el.getBoundingClientRect(), s = getComputedStyle(el);
    // Drawn controls keep a native input beside them for forms, hidden or clipped to a dot.
    return visible(el) && r.width > 2 && r.height > 2 && !el.closest("[aria-hidden=true], [inert]") && !el.closest(transient) && !(s.clip !== "auto" && s.position === "absolute") && s.clipPath !== "inset(50%)";
  });
  // Inspect paint order in the overlap, including a sliver that misses the
  // control's centre. A control inside the bar belongs there.
  const bars = [...root.querySelectorAll("td, th, [role=tablist], .sticky, [style*=sticky], [data-slot=dialog-footer], .flex.gap-2.mt-6")]
    .filter(el => ["sticky", "fixed"].includes(getComputedStyle(el).position) && visible(el))
    .map(el => ({ el, rect: el.getBoundingClientRect() }))
    .filter(({ rect }) => rect.bottom > 0 && rect.top < innerHeight && rect.right > 0 && rect.left < innerWidth);
  const row = '[data-slot="switch"], [data-slot="radio-item"], [data-slot="checkbox-group-item"]';
  for (const control of new Set(controls.map(el => el.closest(row) ?? el))) {
    const r = control.getBoundingClientRect();
    if (r.bottom <= 0 || r.top >= innerHeight || r.right <= 0 || r.left >= innerWidth) continue;
    for (const { el, rect } of bars) {
      if (el.contains(control) || control.contains(el)) continue;
      const left = Math.max(r.left, rect.left, 0), right = Math.min(r.right, rect.right, innerWidth);
      const top = Math.max(r.top, rect.top, 0), bottom = Math.min(r.bottom, rect.bottom, innerHeight);
      if (right <= left || bottom <= top) continue;
      const stack = document.elementsFromPoint((left + right) / 2, (top + bottom) / 2);
      if (control.contains(stack[0]) && stack.includes(el)) {
        add("control-over-bar", control, `固定栏区域内露出了栏外的控件 (${describe(el)})`);
        break;
      }
    }
  }

  for (const el of root.querySelectorAll([
    "[data-slot=detail-list-value]:has(:is(.flex, .inline-flex) > span + button)",
    ".node-gpu-table td:has(.node-gpu-num)", ".node-gpu-num",
    "[data-compare-metrics] [role=tab] [data-label] > span",
    "[data-slot=model-selection]",
  ].join(", "))) {
    if (visible(el) && el.clientWidth && el.scrollWidth > el.clientWidth + 1)
      add("clipped-value", el, `${el.scrollWidth}px of text in ${el.clientWidth}px`);
  }
  for (const el of document.querySelectorAll("ol [aria-atomic=true]:is([role=alert], [role=status]) .font-semibold")) {
    if (visible(el) && (el.scrollWidth > el.clientWidth + 1 || el.scrollHeight > el.clientHeight + 1))
      add("clipped-message", el, "the notification hides part of its message");
  }
  const reachable = [];
  for (const el of controls) {
    const { x, y, w, h } = lost(el);
    const gone = x > w / 2 || y > h / 2;
    if (gone) add("unreachable-control", el, `${Math.round(Math.max(x, y))}px of ${Math.round(x > w / 2 ? w : h)}px cannot be scrolled into view`);
    // A text field or a cell may end in an ellipsis; a button's own edge may not be missing.
    else if ((x > 4 || y > 4) && el.matches("button, [role=button], [role=switch], [role=checkbox], [role=radio]")) add("clipped-control", el, `${Math.round(Math.max(x, y))}px of its ${x > y ? "width" : "height"} is cut off`);
    if (!gone) reachable.push(el);
  }

  // A control something else lies on: it looks fine but does not take the click. One
  // out of view is scrolled to first, then everything goes back where it was.
  const scrolled = new Map();
  const remember = (el) => { for (let a = el.parentElement; a; a = a.parentElement) if (!scrolled.has(a)) scrolled.set(a, [a.scrollLeft, a.scrollTop]); };
  const restore = () => { for (const [a, [left, top]] of scrolled) { if (a.scrollLeft !== left) a.scrollLeft = left; if (a.scrollTop !== top) a.scrollTop = top; } };
  let moved = 0, pressed = 0;
  for (const el of reachable) {
    const at = () => { const r = el.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; };
    const inView = () => {
      const [x, y] = at();
      if (x < 0 || y < 0 || x > innerWidth || y > innerHeight) return false;
      for (let a = el.parentElement; a && a !== document.body; a = a.parentElement) {
        const s = getComputedStyle(a), b = a.getBoundingClientRect();
        if (s.overflowX !== "visible" && (x < b.left || x > b.right)) return false;
        if (s.overflowY !== "visible" && (y < b.top || y > b.bottom)) return false;
      }
      return true;
    };
    if (!inView()) {
      if (++moved > 60) continue;
      remember(el);
      el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
      if (!inView()) { restore(); continue; }
    }
    pressed++;
    const hit = document.elementFromPoint(...at());
    const free = !hit || hit === el || el.contains(hit) || hit.contains(el) || hit.closest(transient) || inTable(hit) || hit.closest("label")?.control === el
      || (/^(INPUT|TEXTAREA|SELECT)$/.test(hit.tagName) && hit.parentElement === el.parentElement) || hit.closest(fields) || el.closest(fields);
    if (!free) add("blocked-control", el, `click lands on ${describe(hit)}`);
    if (scrolled.size) restore();
  }

  // A dialog in the middle of the window stays within 80% of its height, and the
  // buttons that finish it are in the window, without scrolling, in a drawer too.
  let centred = 0, footers = 0;
  for (const dialog of dialogs) {
    const b = dialog.getBoundingClientRect(), middle = dialog.matches(centredSelector);
    if (middle) {
      centred++;
      if (dialog.querySelector("h2") && dialog.scrollHeight > dialog.clientHeight + 1)
        add("scrolling-dialog-title", dialog, `the title scrolls with ${dialog.scrollHeight}px of content in ${dialog.clientHeight}px`);
      if (b.height > innerHeight * 0.8 + 1) add("dialog-too-tall", dialog, `${Math.round(b.height)}px in a window of ${innerHeight}px`);
    }
    const after = (el) => { const out = []; for (let next = el.nextElementSibling; next; next = next.nextElementSibling) out.push(next); return out; };
    // DialogFooter carries no data-slot and a page may change its margin: it is the row of buttons that ends its box
    // (the corner's close button comes later in the markup).
    const ends = (el) => el.matches(footerSelector) || !after(el).some((next) => visible(next) && !/absolute|fixed/.test(getComputedStyle(next).position));
    const rows = [...dialog.querySelectorAll(`${footerSelector}, .flex.gap-2:is(.justify-end, .justify-between)`)].filter(ends);
    const buttons = [...new Set(rows.flatMap((row) => [...row.querySelectorAll("button")]))].filter(visible);
    if (buttons.length) footers++;
    for (const button of buttons) {
      const r = button.getBoundingClientRect();
      const out = Math.max(Math.max(b.top, 0) - r.top, r.bottom - Math.min(b.bottom, innerHeight), Math.max(b.left, 0) - r.left, r.right - Math.min(b.right, innerWidth));
      const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      if (out > 1) add("dialog-button-out-of-view", button, `${Math.round(out)}px outside ${middle ? "the dialog" : "the drawer"}`);
      else if (hit && !button.contains(hit) && !hit.contains(button) && !hit.closest(transient)) add("dialog-button-out-of-view", button, `behind ${describe(hit)}`);
    }
  }

  // A block SVG can stack above anonymous label text even inside a flex button.
  // Measure the text itself, including labels nested by a component.
  for (const el of root.querySelectorAll("button, [role=button], label, a, [role=link], [role=tab], [data-slot=badge]")) {
    if (!visible(el) || !el.querySelector("svg")) continue;
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    const lines = [];
    while (walker.nextNode()) {
      const node = walker.currentNode;
      if (!node.textContent.trim() || node.parentElement.closest("svg, .sr-only, [hidden]")) continue;
      const range = document.createRange();
      range.selectNodeContents(node);
      for (const rect of range.getClientRects()) if (rect.width && rect.height > 2) lines.push(rect);
    }
    if (!lines.length) continue;
    for (const svg of el.querySelectorAll("svg")) {
      if (!visible(svg) || svg.closest("[role=checkbox], [role=switch]")) continue;
      const icon = svg.getBoundingClientRect();
      if (icon.height > 32 || icon.width > 32) continue;
      // A card logo may span a title and subtitle. A stacked icon shares no line.
      if (lines.every(line => icon.bottom <= line.top || icon.top >= line.bottom))
        add("stacked-icon", el, "icon is outside all text lines");
    }
  }

  for (const el of root.querySelectorAll("#container-overrides-env-add, #container-overrides-mount-add")) {
    if (!visible(el)) continue;
    const box = el.getBoundingClientRect(), row = el.parentElement.getBoundingClientRect();
    const content = el.querySelector("[data-slot=button-content]").getBoundingClientRect();
    if (Math.abs(box.left - row.left) > 1 || box.width - content.width > 40 ||
        getComputedStyle(el.querySelector("[data-slot=button-background]")).borderStyle !== "dashed")
      add("add-button-layout", el, "expected left-aligned dashed button sized to content");
  }
  for (const panel of root.querySelectorAll(".deploy-expert-card [role=tabpanel]")) {
    if (!visible(panel)) continue;
    const tabs = panel.closest(".deploy-expert-card").querySelector("[role=tablist]");
    const gap = panel.getBoundingClientRect().top - tabs.getBoundingClientRect().bottom;
    if (gap < 15 || gap > 19) add("expert-tab-gap", panel, String(gap));
  }
  for (const badge of root.querySelectorAll("[data-slot=model-selection] [data-slot=badge]")) {
    if (visible(badge) && badge.nextElementSibling.getBoundingClientRect().left - badge.getBoundingClientRect().right < 4)
      add("model-revision-gap", badge, "revision touches source");
  }
  for (const el of root.querySelectorAll(".deploy-template-option code")) {
    const style = getComputedStyle(el);
    if (visible(el) && (style.borderStyle === "none" || style.backgroundColor === "rgba(0, 0, 0, 0)"))
      add("inline-code", el, "missing border or fill");
  }
  for (const el of root.querySelectorAll(".deploy-choice-icon svg")) {
    if (visible(el) && el.getBoundingClientRect().width !== 16) add("choice-icon-size", el, "expected 16px");
  }
  for (const el of root.querySelectorAll(".deploy-workbench-body [data-slot=table-container]")) {
    if (!visible(el)) continue;
    const note = el.previousElementSibling;
    if (el.querySelector("caption") || !note || Math.abs(el.getBoundingClientRect().top - note.getBoundingClientRect().bottom - 8) > 1)
      add("forecast-gap", el, "expected note 8px above frame");
  }

  for (const el of root.querySelectorAll("[data-slot=table-cell] [data-slot=button]")) {
    if (visible(el) && !el.matches(":hover, :focus-visible") && getComputedStyle(el).textDecorationLine.includes("underline"))
      add("row-link-underline", el, "underlined at rest, unlike the links beside it");
  }
  // A list on the page has its own frame. A second one is only for a group that names itself.
  for (const el of root.querySelectorAll("main [data-slot=table-container]")) {
    if (!visible(el) || el.closest("[role=dialog], [data-slot=container-body]")) continue;
    for (let box = el.parentElement; box && !box.matches("main, table"); box = box.parentElement) {
      const style = getComputedStyle(box);
      if (style.borderTopStyle === "none" || !parseFloat(style.borderTopWidth) || !parseFloat(style.borderLeftWidth)) continue;
      // Zeron's DataTable draws the list's own frame around its scroll area, not on the container.
      if (box.parentElement.matches("[data-slot=data-table]") && !parseFloat(getComputedStyle(el).borderTopWidth)) continue;
      if (!box.querySelector("h2, h3, h4, [data-slot=card-title]")) add("double-frame", box, "a frame without a title around a table that has one");
      break;
    }
  }

  // Counts, times and generated ids differ between two visits; the rest of the name does not.
  const stable = (text) => text.replace(/\b(?=\w*\d)[0-9a-f]{8,}\b/g, "#").replace(/\d+([.,:/-]\d+)*/g, "#")
    .replace(/# ?\w+ ago|just now|# ?(秒|分钟|小时|天)前|刚刚/g, "#");
  return {
    findings, checked: { controls: controls.length, pressed, centred, footers },
    controls: controls.map((el) => { const r = el.getBoundingClientRect(); return { role: el.getAttribute("role") ?? el.tagName.toLowerCase(), name: stable(label(el)), w: r.width, h: r.height, input: /^(INPUT|TEXTAREA)$/.test(el.tagName) }; }),
  };
}

// In the page: whether the console answers this address with its "page not
// found" page (pages/NotFoundPage.tsx), the one full-page empty state that
// shows the address. A page the target branch answers so is new, not changed.
export function showsNotFound() {
  return [...document.querySelectorAll('[data-slot="empty"][data-scope="page"][data-reason="informational"]')]
    .some((empty) => empty.checkVisibility() && [...empty.querySelectorAll("span")].some((one) => one.textContent === location.pathname));
}

// The controls of one state on two builds: `before` is the target branch.
// Each finding has an id, so one that was meant is confirmed like a style change.
export function compareControls(before, after) {
  const key = (one) => `${one.role === "a" ? "link" : one.role} "${one.name}"`;
  const waiting = new Map();
  // A name-less control cannot be told from the next one, so they are counted together.
  for (const one of after) waiting.set(key(one), [...(waiting.get(key(one)) ?? []), one]);
  const findings = [], missing = new Map();
  for (const old of before) {
    const now = waiting.get(key(old))?.shift();
    if (!now) { missing.set(key(old), (missing.get(key(old)) ?? 0) + 1); continue; }
    const was = Math.min(old.w, old.h), is = Math.min(now.w, now.h);
    // A checkbox or switch takes the click on its label and around it too; a button is only what is drawn.
    if (/^(button|tab|combobox)$/.test(old.role) && is < 24 && is < was - 0.5) findings.push({ rule: "control-shrunk", element: key(old), detail: `${Math.round(is * 10) / 10}px, ${Math.round(was * 10) / 10}px on the target branch`, id: `control-shrunk ${key(old)}` });
  }
  for (const [name, count] of missing) {
    // The same control under another role (a link that became a button) is still there.
    const [, text] = name.match(/"(.*)"$/s) ?? [];
    const other = text && [...waiting].find(([one, left]) => left.length >= count && one.endsWith(`"${text}"`));
    if (other) { other[1].splice(0, count); continue; }
    findings.push({ rule: "missing-control", element: name, detail: count > 1 ? `${count} of them are on the target branch only` : "on the target branch only", id: `missing-control ${name}` });
  }
  return findings;
}
