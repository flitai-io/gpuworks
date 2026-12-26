/**
 * watchScrollEdges marks a table's scroll frame with the sides that hide
 * columns, so the pinned columns there draw the edge Zeron's DataTable draws
 * (styles.css). Attributes, not state: scrolling a table renders nothing.
 * Used as the table's ref; React calls the returned cleanup.
 */
export function watchScrollEdges(table: HTMLTableElement | null) {
  const frame = table?.parentElement;
  if (!table || !frame) return;
  const update = () => {
    const most = frame.scrollWidth - frame.clientWidth;
    frame.toggleAttribute("data-hides-left", most > 1 && frame.scrollLeft > 1);
    frame.toggleAttribute("data-hides-right", most > 1 && frame.scrollLeft < most - 1);
  };
  update();
  frame.addEventListener("scroll", update, { passive: true });
  const sizes = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(update);
  sizes?.observe(frame);
  sizes?.observe(table);
  return () => {
    frame.removeEventListener("scroll", update);
    sizes?.disconnect();
  };
}
