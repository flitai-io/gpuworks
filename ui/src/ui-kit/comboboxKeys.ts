import type { KeyboardEvent } from "react";

/**
 * Give this to the input of every Combobox. With the list closed, Base UI's
 * Escape erases what is chosen; here it leaves the choice alone and goes on to
 * the dialog or drawer around the field.
 */
export function keepChoiceOnEscape(event: KeyboardEvent<HTMLInputElement> & { preventBaseUIHandler: () => void }) {
  if (event.key === "Escape" && event.currentTarget.getAttribute("aria-expanded") !== "true") event.preventBaseUIHandler();
}

/** Commit the active option through its normal selection handler, even in a portalled list. */
export function selectOnTab(event: KeyboardEvent<HTMLInputElement> & { preventBaseUIHandler: () => void }, loading = false) {
  const input = event.currentTarget;
  if (event.key !== "Tab" || event.shiftKey || event.nativeEvent.isComposing || event.keyCode === 229 ||
      loading || input.getAttribute("aria-expanded") !== "true") return;
  const active = input.getAttribute("aria-activedescendant");
  const option = active && input.ownerDocument.getElementById(active);
  if (!option || option.matches('[aria-disabled="true"],[data-disabled]')) return;
  event.preventDefault();
  event.preventBaseUIHandler();
  // A second Tab must not toggle off a selected chip.
  if (option.matches('[aria-multiselectable="true"] [aria-selected="true"]')) return;
  option.click();
}
