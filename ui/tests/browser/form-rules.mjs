// Rules for form controls, run by ui-check on every state it visits: a focused
// control (fields, buttons, tabs, switches and boxes) draws one focus mark, and
// the fields of one form share a label size and a left edge.

// Self-contained so Playwright can serialize this function into the page.
export async function formFindings({ dialogs: dialogSelector } = {}) {
  const visible = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.visibility !== "hidden" && Number(s.opacity) > 0.05; };
  const dialogs = [...document.querySelectorAll(dialogSelector ?? "[role=dialog], [role=alertdialog]")].filter(visible);
  const root = dialogs.at(-1) ?? document.querySelector(".app-shell") ?? document.body;
  const findings = [];
  const box = (el) => { const r = el.getBoundingClientRect(); return { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) }; };
  const text = (el) => (el.textContent || el.getAttribute("aria-label") || el.getAttribute("placeholder") || el.id || el.tagName).trim().replace(/\s+/g, " ").slice(0, 40);

  // 1. Labels: those that name a control below them. A checkbox's or switch's
  // label sits beside its control and reads as body text.
  const labels = [...root.querySelectorAll("label[for]")].flatMap((el) => {
    let control = document.getElementById(el.htmlFor);
    if (!visible(el) || !control || !visible(control) || !root.contains(control) || el.contains(control)) return [];
    // The frame the user sees: the outermost box of the control's own height.
    const height = control.getBoundingClientRect().height;
    for (let a = control.parentElement; a && a !== root && !a.contains(el) && a.getBoundingClientRect().height <= height + 14; a = a.parentElement) {
      if (parseFloat(getComputedStyle(a).borderLeftWidth) > 0) control = a;
    }
    return control.getBoundingClientRect().top >= el.getBoundingClientRect().bottom - 2 ? [{ el, control }] : [];
  });
  const sizes = new Map();
  for (const { el } of labels) { const size = getComputedStyle(el).fontSize; sizes.set(size, [...(sizes.get(size) ?? []), el]); }
  if (sizes.size > 1) {
    const [usual, ...others] = [...sizes].sort((a, b) => b[1].length - a[1].length);
    for (const [size, els] of others) findings.push({ rule: "label-size-mixed", element: text(els[0]), detail: `${size}; other labels here use ${usual[0]}`, box: box(els[0]) });
  }
  for (const { el, control } of labels) {
    // The label's own content edge: a required mark may be drawn before the text.
    const off = Math.round(el.getBoundingClientRect().left + parseFloat(getComputedStyle(el).paddingLeft) - control.getBoundingClientRect().left);
    // Further off, the label heads a row of several controls and names a later one.
    if (Math.abs(off) > 2 && Math.abs(off) <= 24) findings.push({ rule: "label-off-edge", element: text(el), detail: `${off}px from its control's left edge`, box: box(el) });
  }

  // 2. Focus. Compare the control and what wraps it before and after focus: one
  // element may change, by a ring or an outline but not both.
  const active = document.activeElement;
  const frame = () => new Promise((done) => { (globalThis.requestAnimationFrame ?? setTimeout)(done); });
  const chain = (el) => { const out = []; for (let a = el; a && a !== root && out.length < 4; a = a.parentElement) out.push(a); return out; };
  const paint = (el) => { const s = getComputedStyle(el); return { outline: s.outlineStyle === "none" || parseFloat(s.outlineWidth) === 0 ? "" : `${s.outlineWidth} ${s.outlineColor}`, shadow: s.boxShadow.split(/,\s*(?=rgb|color|oklch|oklab|lab)/).filter((one) => !/rgba\(0, 0, 0, 0\)/.test(one) && /[1-9]/.test(one.replace(/^[\w-]+\([^)]*\)/, ""))).join(", ") }; };
  const still = document.createElement("style");
  still.textContent = "*, *::before, *::after { transition: none !important; }";
  document.head.append(still);
  const seen = new Set();
  // Tabs open on focus, so only the one already open is tried.
  // Focus moved by a script shows its mark only when asked to; a text field always does.
  const fields = 'input:not([type=hidden]):not([type=file]), textarea, [role="combobox"]';
  const targets = [...root.querySelectorAll(`${fields}, button, [role=button], [role=switch], [role=checkbox], [role=radio], [role=slider]`)]
    .filter((el) => { const r = el.getBoundingClientRect(); return visible(el) && r.width > 2 && r.height > 2 && !el.disabled && !el.readOnly && el.getAttribute("aria-disabled") !== "true" && !el.closest("[aria-hidden=true], [inert]") && !el.matches("[role=tab]:not([aria-selected=true])"); });
  for (const el of targets) {
    // One of each kind is enough: they share their styles.
    const kind = `${el.tagName} ${el.getAttribute("role") ?? el.type ?? ""} ${el.className} ${el.parentElement.className}`;
    if (seen.has(kind) || seen.size >= 40) continue;
    seen.add(kind);
    document.activeElement?.blur?.();
    const els = chain(el), before = els.map(paint);
    el.focus({ preventScroll: true, focusVisible: true });
    if (document.activeElement !== el) continue;
    // A component may draw its mark when it next renders.
    await frame(); await frame();
    const marks = [];
    els.map(paint).forEach((after, i) => {
      if (after.outline && after.outline !== before[i].outline) marks.push(`outline on ${els[i].tagName.toLowerCase()}`);
      if (after.shadow && after.shadow !== before[i].shadow) marks.push(`ring on ${els[i].tagName.toLowerCase()}`);
    });
    if (marks.length > 1) findings.push({ rule: "double-focus", element: text(el), detail: marks.join(", "), box: box(el) });
    el.blur();
  }
  still.remove();
  if (active instanceof HTMLElement && active !== document.body) active.focus({ preventScroll: true });
  return findings;
}
