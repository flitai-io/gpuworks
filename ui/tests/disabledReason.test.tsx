import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { dom } from "./helpers/dom.ts";

const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { DisabledReason } = await import("../src/ui-kit/DisabledReason.tsx");
afterEach(() => cleanup());

test("with a reason the control is disabled, and the keyboard reaches why", async () => {
  let clicks = 0, sent = 0;
  render(<form onSubmit={(event) => { event.preventDefault(); sent++; }}><input aria-label="name" /><DisabledReason reason="The storage is read-only"><button onClick={() => clicks++}>Delete</button></DisabledReason></form>);
  const button = screen.getByRole("button", { name: "Delete" }) as HTMLButtonElement;
  assert.equal(button.getAttribute("aria-disabled"), "true");
  assert.equal(document.getElementById(button.getAttribute("aria-describedby")!)?.textContent, "The storage is read-only");
  const user = userEvent.setup({ document: dom.window.document });
  await user.type(screen.getByRole("textbox"), "x{Enter}");
  await user.tab();
  assert.equal(document.activeElement === button, true, "the button itself is reached, so its name is read");
  await waitFor(() => assert.equal(screen.getAllByText("The storage is read-only").length, 2, "shown beside the hidden description"), { timeout: 3000 });
  assert.equal(document.getElementById(button.getAttribute("aria-describedby")!)?.getAttribute("role"), "tooltip", "the reason is read once");
  await user.keyboard("{Enter} ");
  await user.click(button);
  assert.deepEqual([clicks, sent], [0, 0]);
});

test("without a reason the control is left as it is", () => {
  render(<DisabledReason reason={null}><button>Delete</button></DisabledReason>);
  assert.equal(screen.getByRole("button", { name: "Delete" }).hasAttribute("aria-disabled"), false);
});
