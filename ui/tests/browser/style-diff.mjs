// What changed between two builds, said per component instead of per page.
// ui-check and component-gallery read the styles of every shared component in a
// state on both builds, pair them up, and merge equal changes: a checkbox that
// went from 20px to 16px is one line with the places it shows, not one line
// for every page that has a checkbox.

// Runs in the page, self-contained so Playwright can serialize it.
export function readStyles() {
  const canvas = new OffscreenCanvas(1, 1).getContext("2d", { willReadFrequently: true });
  const known = new Map();
  // One notation for a colour however the stylesheet wrote it.
  const color = (value) => {
    if (!known.has(value)) {
      canvas.clearRect(0, 0, 1, 1); canvas.fillStyle = "#000"; canvas.fillStyle = value; canvas.fillRect(0, 0, 1, 1);
      const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data;
      known.set(value, a === 0 ? "none" : `#${[r, g, b].map((n) => n.toString(16).padStart(2, "0")).join("")}${a < 255 ? ` ${Math.round(a / 2.55)}%` : ""}`);
    }
    return known.get(value);
  };
  const shadow = (value) => value === "none" ? "none" : value.split(/,\s*(?=rgb|color|okl|lab|#)/)
    .map((one) => { const [, paint, rest] = one.match(/^([a-z-]+\([^)]*\)|#\w+)\s*(.*)$/) ?? [null, "transparent", one]; return [color(paint), rest]; })
    .filter(([paint]) => paint !== "none").map((part) => part.join(" ")).join(", ") || "none";
  const visible = (el) => { const r = el.getBoundingClientRect(); const s = getComputedStyle(el); return r.width > 0 && r.height > 0 && s.visibility !== "hidden" && Number(s.opacity) > 0.05; };
  const roles = "button checkbox radio switch tab tablist menuitem menuitemradio combobox option dialog";
  const kindOf = (el) => {
    const role = el.getAttribute("role") ?? { BUTTON: "button", INPUT: "input", TEXTAREA: "textarea", LABEL: "label", TH: "table-head", TD: "table-cell", H1: "heading", H2: "heading", H3: "heading" }[el.tagName];
    if (role && (roles.includes(role) || !el.dataset.slot)) return role;
    return el.dataset.slot;
  };
  const items = [];
  for (const el of document.querySelectorAll("[data-slot], [role], button, input, textarea, label, th, td, h1, h2, h3")) {
    const kind = kindOf(el);
    if (!kind || !visible(el) || el.closest("svg")) continue;
    const s = getComputedStyle(el), r = el.getBoundingClientRect();
    if (r.width < 3 || r.height < 3) continue; // the native input a drawn control keeps for forms
    const text = (el.getAttribute("aria-label") || el.innerText || el.getAttribute("placeholder") || "").trim().replace(/\s+/g, " ").slice(0, 60);
    const px = (value) => `${Math.round(parseFloat(value) * 2) / 2}px`;
    const border = (side) => parseFloat(s[`border${side}Width`]) > 0 ? `${s[`border${side}Width`]} ${color(s[`border${side}Color`])}` : "none";
    // One value where all sides agree, else each of them in CSS order.
    const sides = (...values) => new Set(values).size === 1 ? values[0] : values.join(" / ");
    items.push({
      kind, text, box: { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) },
      style: {
        "font-size": s.fontSize, "font-weight": s.fontWeight, color: color(s.color), background: color(s.backgroundColor),
        // A pinned table cell and a skeleton are painted this way.
        "background-image": s.backgroundImage === "none" ? "none" : s.backgroundImage.replace(/(?:rgba?|okl(?:ab|ch)|color)\([^()]*\)/g, color).slice(0, 200),
        border: sides(border("Top"), border("Right"), border("Bottom"), border("Left")),
        radius: sides(s.borderTopLeftRadius, s.borderTopRightRadius, s.borderBottomRightRadius, s.borderBottomLeftRadius),
        shadow: shadow(s.boxShadow), "padding-x": sides(px(s.paddingLeft), px(s.paddingRight)), "padding-y": sides(px(s.paddingTop), px(s.paddingBottom)), gap: s.columnGap,
        // A block's height follows its content; a control's is its own.
        ...(/^(button|checkbox|radio|switch|tab|menuitem|menuitemradio|combobox|option|input|badge)$/.test(kind) ? { height: px(r.height) } : {}),
        ...(/^(checkbox|radio|switch)$/.test(kind) ? { width: px(r.width) } : {}),
      },
    });
  }
  return items;
}

// Pairs the elements of one state: same kind and text, in document order.
export function compareStyles(before, after) {
  const key = (item) => `${item.kind}\n${item.text}`;
  const waiting = new Map();
  for (const item of before) waiting.set(key(item), [...(waiting.get(key(item)) ?? []), item]);
  const changes = [], added = [];
  for (const item of after) {
    const old = waiting.get(key(item))?.shift();
    if (!old) { added.push(item); continue; }
    for (const [property, value] of Object.entries(item.style)) {
      if (old.style[property] !== value) changes.push({ kind: item.kind, text: item.text, box: item.box, was: old.box, property, from: old.style[property] ?? "none", to: value });
    }
  }
  return { changes, added, removed: [...waiting.values()].flat() };
}

// The parts of a state's picture its listed changes account for: where each
// changed component is and was. A change of size also moves what comes after
// it, so then the components that only moved count too. What differs outside
// these boxes has no line in the report and needs a look at the picture.
export function explainedBoxes({ changes }, before, after) {
  const boxes = changes.flatMap((change) => [change.box, change.was]);
  if (!changes.some((change) => /^(height|width|padding|gap|font|border)/.test(change.property))) return boxes;
  const key = (item) => `${item.kind}\n${item.text}`, waiting = new Map();
  for (const item of before) waiting.set(key(item), [...(waiting.get(key(item)) ?? []), item]);
  for (const item of after) {
    const old = waiting.get(key(item))?.shift();
    if (old && ["x", "y", "w", "h"].some((side) => old.box[side] !== item.box[side])) boxes.push(item.box, old.box);
  }
  return boxes;
}

// Merges the changes of all states. Each group has a stable id, so a list of
// ids a person has confirmed keeps them out of the next report.
export function groupChanges(entries) {
  const groups = new Map();
  for (const { place, changes } of entries) for (const change of changes) {
    const id = `${change.kind} ${change.property}: ${change.from} -> ${change.to}`;
    const group = groups.get(id) ?? { id, kind: change.kind, property: change.property, from: change.from, to: change.to, count: 0, places: [], sample: null };
    group.count++;
    if (!group.places.includes(place)) group.places.push(place);
    group.sample ??= { place, text: change.text, box: change.box };
    groups.set(id, group);
  }
  // A component's own layers (button-label in button) repeat its change; one line is enough.
  for (const [id, group] of groups) {
    for (let parent = group.kind; parent.includes("-");) {
      parent = parent.slice(0, parent.lastIndexOf("-"));
      if (groups.has(id.replace(group.kind, parent))) { groups.delete(id); break; }
    }
  }
  return [...groups.values()].sort((a, b) => b.places.length - a.places.length || b.count - a.count || a.id.localeCompare(b.id));
}

const escape = (value) => String(value).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", "\"": "&quot;" }[c]));

// One table per component; `accepted` holds the ids already confirmed.
export function groupsHtml(groups, accepted = new Set()) {
  const open = groups.filter((group) => !accepted.has(group.id));
  const kinds = [...new Set(open.map((group) => group.kind))];
  const swatch = (value) => { const hex = /#[0-9a-f]{6}/.exec(value)?.[0]; return `${hex ? `<i style="background:${hex}"></i>` : ""}${escape(value)}`; };
  return `<p>${kinds.length} 个组件、${open.length} 项变化待确认，${groups.length - open.length} 项已确认过。</p>${kinds.map((kind) => `<h3>${escape(kind)}</h3><table><tr><th>属性</th><th>原来</th><th>现在</th><th>出现位置</th><th>例子</th></tr>${
    open.filter((group) => group.kind === kind).map((group) => `<tr><td>${escape(group.property)}</td><td>${swatch(group.from)}</td><td>${swatch(group.to)}</td><td title="${escape(group.places.join("\n"))}">${group.places.length} 个界面，${group.count} 处</td><td>${escape(group.sample.place)}：${escape(group.sample.text || "（无文字）")}</td></tr>`).join("")}</table>`).join("")}`;
}
