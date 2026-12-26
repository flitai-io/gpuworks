import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

const { cleanup, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { SearchField } = await import("../src/ui-kit/SearchField.tsx");
afterEach(cleanup);

for (const language of ["en", "zh"] as const) {
  test(`clear returns focus to the search box for immediate typing (${language})`, async () => {
    const { i18n, locale } = await createI18n(["common"], language);
    const changes: string[] = [];
    render(<I18nextProvider i18n={i18n}>
      <SearchField label="Search" value="old" onChange={text => changes.push(text)} />
    </I18nextProvider>);
    const user = userEvent.setup();
    const box = screen.getByRole("searchbox") as HTMLInputElement;
    await user.click(screen.getByRole("button", { name: locale.common.picker.clear }));
    assert.ok(document.activeElement === box);
    await user.keyboard("x");
    assert.equal(box.value, "x");
    assert.deepEqual(changes, ["", "x"]);
  });
}
