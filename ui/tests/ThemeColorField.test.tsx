import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React, { useState } from "react";
import { I18nextProvider } from "react-i18next";
import type { Branding } from "../src/api";
import { createI18n } from "./helpers/dom.ts";

const { cleanup, render, screen, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: ThemeColorField } = await import("../src/pages/settings/ThemeColorField.tsx");
const { i18n } = await createI18n(["settings", "colorMode"]);
// user-event uses CSS.escape to find other radios in the same group.
window.CSS ??= { escape: (value: string) => value.replace(/[^\w-]/g, (char) => `\\${char}`) } as typeof CSS;
afterEach(cleanup);

function Appearance({ disabled = false }: { disabled?: boolean }) {
  const [mode, setMode] = useState<Branding["theme_mode"]>("");
  const [color, setColor] = useState("");
  return <I18nextProvider i18n={i18n}>
    <ThemeColorField mode={mode} modes={["light", "dark", "system"]} onModeChange={setMode}
      value={color} colors={["sky", "turquoise", "grass", "olive", "amber", "cinnabar", "violet", "iris"]}
      onChange={setColor} previewing={Boolean(mode || color)} disabled={disabled} />
  </I18nextProvider>;
}

test("appearance groups follow server order and return empty defaults on keyboard re-selection", async () => {
  const user = userEvent.setup();
  render(<Appearance />);
  const mode = within(screen.getByRole("radiogroup", { name: "Default appearance" }));
  const color = within(screen.getByRole("radiogroup", { name: "Theme color" }));
  assert.equal(screen.queryByText("Previewing. Save to apply."), null);
  mode.getByRole("radio", { name: "Light", checked: true }).focus();
  await user.keyboard("{ArrowRight}");
  assert.equal(document.activeElement, mode.getByRole("radio", { name: "Dark", checked: true }));
  await user.keyboard("{ArrowRight}");
  assert.equal(document.activeElement, mode.getByRole("radio", { name: "Match system", checked: true }));
  assert.ok(screen.getByText("Previewing. Save to apply."));
  await user.keyboard("{ArrowRight}");
  assert.equal(screen.queryByText("Previewing. Save to apply."), null);
  await user.tab();
  await user.tab();
  assert.equal(document.activeElement, color.getByRole("radio", { name: "Sky blue", checked: true }));
  await user.keyboard("{ArrowLeft}");
  assert.equal(document.activeElement, color.getByRole("radio", { name: "Iris", checked: true }));
  assert.ok(screen.getByText("Iris"));
  assert.ok(screen.getByText("Previewing. Save to apply."));
  await user.keyboard("{ArrowRight}");
  assert.equal(screen.queryByText("Previewing. Save to apply."), null);
});

test("read-only appearance keeps every colour named and prevents edits to either group", async () => {
  const user = userEvent.setup();
  render(<Appearance disabled />);
  const color = within(screen.getByRole("radiogroup", { name: "Theme color" }));
  const names = ["Sky blue", "Turquoise", "Greenery", "Olive", "Amber", "Cinnabar", "Violet", "Iris"];
  assert.deepEqual(color.getAllByRole("radio").map((item) => item.getAttribute("aria-label")), names);
  for (const name of names) assert.ok(color.getByTitle(name));
  assert.equal(screen.getAllByRole("radio").every((radio) => radio.matches(":disabled")), true);
  await user.click(screen.getByRole("radio", { name: "Dark" }));
  await user.click(color.getByRole("radio", { name: "Greenery" }));
  assert.ok(screen.getByRole("radio", { name: "Light", checked: true }));
  assert.ok(color.getByRole("radio", { name: "Sky blue", checked: true }));
  assert.equal(screen.queryByText("Previewing. Save to apply."), null);
});

test("the miniature shows one appearance, or both when it follows the system", () => {
  const miniatures = (mode: string) => {
    const { container, unmount } = render(<I18nextProvider i18n={i18n}>
      <ThemeColorField mode={mode as Branding["theme_mode"]} modes={["light", "dark", "system"]} onModeChange={() => {}}
        value="" colors={["sky"]} onChange={() => {}} previewing={false} disabled={false} />
    </I18nextProvider>);
    const count = container.querySelectorAll('svg[viewBox="0 0 228 128"]').length;
    unmount();
    return count;
  };
  assert.deepEqual(["", "light", "dark", "system"].map(miniatures), [1, 1, 1, 2]);
});
