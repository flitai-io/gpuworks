// Runs in the page, including on portals outside the page or dialog.
export function popupFindings(root = document) {
  const findings = [], checked = { popups: 0, rows: 0 };
  const panels = "[role=listbox], [role=menu], [data-slot=popover-content] [data-slot=checkbox-group]";
  const items = "[role=option], [role=menuitem], [role=menuitemradio], [role=menuitemcheckbox], [data-slot=checkbox-group-item]";
  const visible = el => el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true });
  const label = el => `${el.getAttribute("role") || el.dataset.slot || el.tagName.toLowerCase()} "${(el.getAttribute("aria-label") || el.innerText).trim().replace(/\s+/g, " ").slice(0, 60)}"`;
  const add = (rule, el, detail) => {
    const { x, y, width, height } = el.getBoundingClientRect();
    findings.push({ rule, element: label(el), detail, box: { x: Math.round(x), y: Math.round(y), w: Math.round(width), h: Math.round(height) } });
  };

  // A Range includes the invisible tail of an ellipsized line. Only overflow
  // boxes clip it; the option's own bounds are what we test against.
  function textRects(row, clipped) {
    const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
    const range = document.createRange(), rects = [];
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const parent = node.parentElement;
      if (!node.textContent.trim() || !visible(parent) || parent.closest("svg, .sr-only") || parent.closest(items) !== row) continue;
      let left = 0, top = 0, right = innerWidth, bottom = innerHeight;
      // Scrolling can reveal a line clipped by the list, but not by its own row.
      let rowTop = -Infinity, rowBottom = Infinity, clamped = false, scrollable = false;
      for (let el = parent; el && el !== document.documentElement; el = el.parentElement) {
        const s = getComputedStyle(el);
        if (s.clip !== "auto" && s.position === "absolute") { right = left; break; }
        if (s.display === "inline" || (s.overflowX === "visible" && s.overflowY === "visible")) continue;
        const box = el.getBoundingClientRect();
        if (s.overflowX !== "visible") { left = Math.max(left, box.left); right = Math.min(right, box.right); }
        if (s.overflowY !== "visible") {
          top = Math.max(top, box.top);
          bottom = Math.min(bottom, box.bottom);
          if (/auto|scroll/.test(s.overflowY) && el.scrollHeight > el.clientHeight) scrollable = true;
          if (row.contains(el) || (!scrollable && /hidden|clip/.test(s.overflowY))) {
            rowTop = Math.max(rowTop, box.top);
            rowBottom = Math.min(rowBottom, box.bottom);
            if (parseInt(s.webkitLineClamp, 10) > 0) clamped = true;
          }
        }
      }
      range.selectNodeContents(node);
      const lines = [...range.getClientRects()].filter(r => r.width > 0 && r.height > 0);
      // Ellipsizing a name is fine. Losing the entire badge after it is not.
      const lost = parent !== row && lines.length && lines.every(r => r.right <= left || r.left >= right);
      const cut = !clamped && lines.some(r => r.top < rowTop - 1 || r.bottom > rowBottom + 1);
      if ((lost || cut) && !clipped.has(row)) {
        clipped.add(row);
        const reason = lost ? "child text hidden horizontally" : "text clipped vertically";
        add("option-clipped", row, `${reason}: ${node.textContent.trim().slice(0, 40)}`);
      }
      for (const r of lines) {
        const line = { left: Math.max(left, r.left), top: Math.max(top, r.top), right: Math.min(right, r.right), bottom: Math.min(bottom, r.bottom) };
        if (line.left < line.right && line.top < line.bottom) rects.push({ ...line, node });
      }
    }
    return rects;
  }

  for (const panel of root.matches?.(panels) ? [root] : root.querySelectorAll(panels)) {
    const surface = panel.closest("[data-slot=combobox-content], [data-slot=popover-content]") ?? panel;
    const rect = surface.getBoundingClientRect();
    if (!visible(surface) || !rect.width || !rect.height) continue;
    checked.popups++;
    if (rect.left < -1 || rect.top < -1 || rect.right > innerWidth + 1 || rect.bottom > innerHeight + 1)
      add("popup-off-window", surface, `outside ${innerWidth}×${innerHeight}`);

    const rows = [...panel.querySelectorAll(items)].filter(row => row.closest(panels) === panel && visible(row));
    const overflow = new Set(), overlap = new Set(), clipped = new Set();
    checked.rows += rows.length;
    function inspect() {
      const pieces = [];
      for (const row of rows) {
        const box = row.getBoundingClientRect();
        if (box.bottom <= 0 || box.top >= innerHeight) continue;
        for (const r of textRects(row, clipped)) {
          const over = Math.max(box.left - r.left, box.top - r.top, r.right - box.right, r.bottom - box.bottom);
          if (over > 1 && !overflow.has(row)) {
            overflow.add(row);
            add("option-overflow", row, `text extends ${Math.round(over)}px outside the row`);
          }
          for (const other of pieces) {
            if (other.node === r.node || overlap.has(row)) continue;
            // Adjacent lines in one option can share a pixel of font leading.
            if (other.row === row && Math.min(r.bottom, other.bottom) - Math.max(r.top, other.top) <= 1) continue;
            if (r.left < other.right && other.left < r.right && r.top < other.bottom && other.top < r.bottom) {
              overlap.add(row);
              add("option-overlap", row, other.row === row ? "overlapping text inside option" : `over ${label(other.row)}`);
            }
          }
          pieces.push({ row, ...r });
        }
      }
    }

    inspect();
    // Keep one line in common across scroll positions to catch overlapping neighbours.
    const scrollers = new Set();
    for (const row of rows) {
      for (let el = row.parentElement; el; el = el.parentElement) {
        if (el.scrollHeight > el.clientHeight && el.clientHeight && /auto|scroll/.test(getComputedStyle(el).overflowY)) scrollers.add(el);
        if (el === surface) break;
      }
    }
    for (const el of scrollers) {
      const top = el.scrollTop, end = el.scrollHeight - el.clientHeight;
      try {
        for (let y = 0; ; y += Math.max(1, Math.floor(el.clientHeight * 0.8))) {
          const next = Math.min(y, end);
          if (next !== top) {
            el.scrollTo({ top: next, behavior: "instant" });
            inspect();
          }
          if (next === end) break;
        }
      } finally {
        el.scrollTo({ top, behavior: "instant" });
      }
    }
  }
  return { findings, checked };
}
