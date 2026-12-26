import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { list } from "./helpers/listPage.ts";

// The console Switch captures the pointer on press; jsdom has no pointer capture.
Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });

const { i18n, locale } = await createI18n(["settings"]);
const settingsLocale = locale.settings;

const { MemoryRouter, Route, Routes } = await import("react-router-dom");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const apiModule = await import("../src/api.ts");
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const SettingsPage = (await import("../src/pages/SettingsPage.tsx")).default;

afterEach(() => {
  cleanup();
  message.destroy();
});

const text = (key: string) => settingsLocale.orphanCleanup[key] as string;

async function findOrphanToggle() {
  const title = await screen.findByText(text("title"));
  const card = title.closest("section") as HTMLElement;
  return within(card).getByRole("switch");
}

function stubAPI(
  settingsValue: Record<string, unknown> | Error,
  onPut?: (key: string, value: unknown) => Promise<void> | void,
) {
  const puts: { key: string; value: unknown }[] = [];
  const original = {
    settings: apiModule.api.settings,
    putSetting: apiModule.api.putSetting,
   
    aiConfigs: apiModule.api.aiConfigs,
  };
  apiModule.api.settings = async () => {
    if (settingsValue instanceof Error) throw settingsValue;
    return settingsValue as never;
  };
  apiModule.api.putSetting = async (key: string, value: unknown) => {
    puts.push({ key, value });
    await onPut?.(key, value);
  };
  apiModule.api.aiConfigs = async () => list([]);
  return {
    puts,
    restore: () => {
      apiModule.api.settings = original.settings;
      apiModule.api.putSetting = original.putSetting;
      apiModule.api.aiConfigs = original.aiConfigs;
    },
  };
}

function renderPage() {
  return render(
    <I18nextProvider i18n={i18n}>
      <FeedbackHost />
      <MemoryRouter initialEntries={["/settings#orphan-cleanup"]}>
        <Routes>
          <Route path="*" element={<SettingsPage />} />
        </Routes>
      </MemoryRouter>
    </I18nextProvider>,
  );
}

test("shows the orphan cleanup toggle unchecked by default and saves the enabled value", async () => {
  const stub = stubAPI({ orphan_cleanup: false });
  try {
    renderPage();
    const toggle = await findOrphanToggle();
    assert.equal((toggle as HTMLInputElement).getAttribute("aria-checked"), "false");

    await userEvent.click(toggle);
    const card = toggle.closest("section") as HTMLElement;
    await userEvent.click(within(card).getByRole("button", { name: settingsLocale.common.save as string }));
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.equal(stub.puts[0].key, "orphan_cleanup");
    assert.equal(stub.puts[0].value, true);
  } finally {
    stub.restore();
  }
});

test("reflects an already-enabled setting and keeps it unchecked when loading fails", async () => {
  const stub = stubAPI({ orphan_cleanup: true });
  try {
    renderPage();
    const toggle = await findOrphanToggle();
    // The card renders before the settings promise resolves, so the checked
    // state arrives asynchronously; a slow runner asserting too early would
    // read the pre-load default.
    await waitFor(() => assert.equal((toggle as HTMLInputElement).getAttribute("aria-checked"), "true"));
  } finally {
    stub.restore();
  }

  cleanup();

  const failing = stubAPI(new Error("settings unavailable"));
  try {
    renderPage();
    const toggle = await findOrphanToggle();
    assert.equal((toggle as HTMLInputElement).getAttribute("aria-checked"), "false");
  } finally {
    failing.restore();
  }
});

test("toggles and saves from the keyboard, blocks duplicate submits while in flight and announces success", async () => {
  let finishSave!: () => void;
  const stub = stubAPI(
    { orphan_cleanup: false },
    () => new Promise<void>((resolve) => { finishSave = resolve; }),
  );
  try {
    renderPage();
    const toggle = await findOrphanToggle();
    assert.equal(toggle.getAttribute("aria-checked"), "false");
    toggle.focus();
    await userEvent.keyboard(" ");
    await waitFor(() => assert.equal(toggle.getAttribute("aria-checked"), "true"));

    const card = toggle.closest("section") as HTMLElement;
    const saveBtn = within(card).getByRole("button", { name: settingsLocale.common.save as string }) as HTMLButtonElement;
    saveBtn.focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.equal(saveBtn.disabled, true);
    assert.equal(saveBtn.getAttribute("aria-busy"), "true");
    await userEvent.click(saveBtn);
    assert.equal(stub.puts.length, 1, "clicking save while in flight does not send a second request");

    finishSave();
    assert.ok(await screen.findByText(settingsLocale.common.saved as string));
    await waitFor(() => assert.equal(saveBtn.disabled, false));
    assert.deepEqual(stub.puts[0], { key: "orphan_cleanup", value: true });
  } finally {
    stub.restore();
  }
});

test("shows the error toast and keeps the toggle state when saving fails", async () => {
  const stub = stubAPI(
    { orphan_cleanup: false },
    async () => { throw new Error("write failed"); },
  );
  try {
    renderPage();
    const toggle = await findOrphanToggle();
    await userEvent.click(toggle);
    assert.equal(toggle.getAttribute("aria-checked"), "true");

    const card = toggle.closest("section") as HTMLElement;
    const saveBtn = within(card).getByRole("button", { name: settingsLocale.common.save as string }) as HTMLButtonElement;
    await userEvent.click(saveBtn);
    assert.ok(await screen.findByText(i18n.t("error.save", { detail: "write failed" })));
    await waitFor(() => assert.equal(saveBtn.disabled, false));
    assert.equal(toggle.getAttribute("aria-checked"), "true");
  } finally {
    stub.restore();
  }
});
