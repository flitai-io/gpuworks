/** How long the cards of a page may take to load and push each other down. */
const SETTLE_MS = 3000;
/**
 * followCard brings a card into view and keeps it there while the cards above
 * it load their data and grow, until the user scrolls on their own. The answer
 * ends it.
 */
export function followCard(card: HTMLElement): () => void {
  const jump = () => card.scrollIntoView?.({ block: "start" });
  jump();
  if (typeof ResizeObserver === "undefined") return () => undefined;
  const observer = new ResizeObserver(jump);
  const stop = () => {
    window.clearTimeout(timer);
    observer.disconnect();
    window.removeEventListener("wheel", stop);
    window.removeEventListener("touchmove", stop);
    window.removeEventListener("keydown", stop);
  };
  const timer = window.setTimeout(stop, SETTLE_MS);
  // The page scrolls in a box of its own, so the body may keep its size: what
  // grows is one of the boxes around the card.
  for (let box = card.parentElement; box; box = box.parentElement) observer.observe(box);
  window.addEventListener("wheel", stop, { passive: true });
  window.addEventListener("touchmove", stop, { passive: true });
  window.addEventListener("keydown", stop);
  return stop;
}
