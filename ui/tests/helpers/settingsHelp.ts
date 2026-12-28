import assert from "node:assert/strict";
import type { UserEvent } from "@testing-library/user-event";

export async function checkSettingsHelp(user: Pick<UserEvent, "hover" | "unhover">, name: string, hint: string, detail: string) {
  const { screen, waitFor, within } = await import("@testing-library/react");
  const line = await screen.findByText(hint);
  const mark = within(line).getByRole("button", { name, exact: true });
  assert.equal(Boolean(mark.closest("label")), false);
  assert.equal(Boolean(screen.queryByText(detail)), false);
  await user.hover(mark);
  await waitFor(() => assert.ok(screen.getAllByRole("tooltip").some((tip) => tip.textContent === detail)));
  await user.unhover(mark);
}
