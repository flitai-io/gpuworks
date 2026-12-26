import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import React, { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import type { PlaygroundModel } from "../src/pages/playground/types.ts";

if (!("getAnimations" in dom.window.Element.prototype)) {
  Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
}

const { i18n, locale } = await createI18n(["playground"]);
const { MemoryRouter, Route, Routes } = await import("react-router-dom");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { resetAnimationFrameScheduler } = await import("@base-ui/utils/useAnimationFrame");
const { default: ViewCodeModal } = await import("../src/pages/playground/ViewCodeModal.tsx");

const c = locale.playground.code as Record<string, string>;

const baseModel = (overrides: Partial<PlaygroundModel> = {}): PlaygroundModel => ({
  id: "qwen-chat",
  label: "qwen-chat",
  capability: "chat",
  operations: [],
  sleeping: false,
  public_data_plane: true,
  ...overrides,
});

const baseBody = (overrides: Record<string, unknown> = {}): Record<string, unknown> => ({
  model: "qwen-chat",
  messages: [{ role: "user", content: "it's working" }],
  stream: true,
  ...overrides,
});

function mountModal(props: { open: boolean; onClose: () => void; body?: Record<string, unknown>; model?: PlaygroundModel }) {
  const tree = (next: typeof props) => (
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={["/playground/chat"]}>
        <Routes>
          <Route
            path="/playground/chat"
            element={(
              <ViewCodeModal
                open={next.open}
                onClose={next.onClose}
                body={next.body ?? baseBody()}
                model={next.model ?? baseModel()}
              />
            )}
          />
          <Route path="/apikeys" element={<h1>API Keys Page</h1>} />
        </Routes>
      </MemoryRouter>
    </I18nextProvider>
  );
  const view = render(tree(props));
  return {
    ...view,
    rerenderModal: (next: typeof props) => view.rerender(tree(next)),
  };
}

beforeEach(() => resetAnimationFrameScheduler());
afterEach(() => {
  cleanup();
  resetAnimationFrameScheduler();
});

test("renders nothing when closed, and shows cURL snippet by default when opened", async () => {
  const { rerenderModal } = mountModal({ open: false, onClose: () => undefined });
  assert.equal(screen.queryByRole("dialog") === null, true);

  rerenderModal({ open: true, onClose: () => undefined });
  const dialog = await screen.findByRole("dialog", { name: c.title });
  assert.equal(within(dialog).queryByText(c.externalWarning) === null, true);
  assert.equal(within(dialog).getByRole("tab", { name: "cURL" }).getAttribute("aria-selected"), "true");
  const code = dialog.querySelector("pre.playground-code")?.textContent ?? "";
  assert.match(code, /curl 'http:\/\/localhost\/v1\/chat\/completions'/);
  assert.match(code, /Authorization: Bearer <API Token>/);
  assert.match(code, /"model": "qwen-chat"/);
  assert.match(code, /it'"'"'s working/);
});

test("shows external warning and strips external model prefix in generated payload", async () => {
  mountModal({
    open: true,
    onClose: () => undefined,
    model: baseModel({ id: "ext:openai:gpt-4o", external: true, public_data_plane: false }),
    body: baseBody({ model: "ext:openai:gpt-4o" }),
  });
  const dialog = await screen.findByRole("dialog", { name: c.title });
  assert.ok(within(dialog).getByText(c.externalWarning));
  const code = dialog.querySelector("pre.playground-code")?.textContent ?? "";
  assert.match(code, /"model": "gpt-4o"/);
  assert.equal(code.includes("ext:openai:"), false);
});

test("switches between cURL and Python via click and keyboard, keeps tab across prop updates and reopening", async () => {
  const user = userEvent.setup({ document: dom.window.document });
  const { rerenderModal } = mountModal({ open: true, onClose: () => undefined });
  const dialog = await screen.findByRole("dialog", { name: c.title });

  await user.click(within(dialog).getByRole("tab", { name: "Python" }));
  await waitFor(() => {
    const code = dialog.querySelector("pre.playground-code")?.textContent ?? "";
    assert.match(code, /from openai import OpenAI/);
    assert.match(code, /base_url="http:\/\/localhost\/v1"/);
  });

  // A parent re-render with fresh object references must not reset the chosen tab.
  rerenderModal({
    open: true,
    onClose: () => undefined,
    body: baseBody({ messages: [{ role: "user", content: "updated prompt" }] }),
    model: baseModel(),
  });
  assert.equal(within(dialog).getByRole("tab", { name: "Python" }).getAttribute("aria-selected"), "true");
  assert.match(dialog.querySelector("pre.playground-code")?.textContent ?? "", /updated prompt/);

  // Keyboard navigation returns to cURL.
  const pythonTab = within(dialog).getByRole("tab", { name: "Python" });
  pythonTab.focus();
  await user.keyboard("{ArrowLeft}{Enter}");
  await waitFor(() => assert.equal(within(dialog).getByRole("tab", { name: "cURL" }).getAttribute("aria-selected"), "true"));

  // Switch to Python, then close and reopen: reopening keeps the selected tab.
  await user.click(within(dialog).getByRole("tab", { name: "Python" }));
  await waitFor(() => assert.equal(within(dialog).getByRole("tab", { name: "Python" }).getAttribute("aria-selected"), "true"));
  rerenderModal({ open: false, onClose: () => undefined });
  await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true));
  rerenderModal({ open: true, onClose: () => undefined });
  const reopened = await screen.findByRole("dialog", { name: c.title });
  assert.equal(within(reopened).getByRole("tab", { name: "Python" }).getAttribute("aria-selected"), "true");
});

test("closes from footer button, top-right close button, Escape key, and Manage API Tokens link", async () => {
  const user = userEvent.setup({ document: dom.window.document });
  let closed = 0;

  function Harness() {
    const [open, setOpen] = useState(true);
    return (
      <I18nextProvider i18n={i18n}>
        <MemoryRouter initialEntries={["/playground/chat"]}>
          <Routes>
            <Route
              path="/playground/chat"
              element={(
                <>
                  <button type="button" onClick={() => setOpen(true)}>Reopen</button>
                  <ViewCodeModal
                    open={open}
                    onClose={() => { closed += 1; setOpen(false); }}
                    body={baseBody()}
                    model={baseModel()}
                  />
                </>
              )}
            />
            <Route path="/apikeys" element={<h1>API Keys Page</h1>} />
          </Routes>
        </MemoryRouter>
      </I18nextProvider>
    );
  }

  render(<Harness />);

  // 1. Footer Close button
  let dialog = await screen.findByRole("dialog", { name: c.title });
  const closeButtons = () => within(dialog).getAllByRole("button", { name: c.close });
  assert.equal(closeButtons().length, 2);
  await user.click(closeButtons()[0]);
  await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true));
  assert.equal(closed, 1);

  // 2. Top-right X close button
  await user.click(screen.getByRole("button", { name: "Reopen" }));
  dialog = await screen.findByRole("dialog", { name: c.title });
  await user.click(closeButtons()[1]);
  await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true));
  assert.equal(closed, 2);

  // 3. Escape key
  await user.click(screen.getByRole("button", { name: "Reopen" }));
  await screen.findByRole("dialog", { name: c.title });
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true));
  assert.equal(closed, 3);

  // 4. Manage API Tokens link navigates to /apikeys and calls onClose
  await user.click(screen.getByRole("button", { name: "Reopen" }));
  dialog = await screen.findByRole("dialog", { name: c.title });
  const link = within(dialog).getByRole("link", { name: c.manageKeys });
  assert.equal(link.getAttribute("href"), "/apikeys?tab=inference");
  await user.click(link);
  await screen.findByRole("heading", { name: "API Keys Page" });
  assert.equal(closed, 4);
});

test("arrow keys move code tab focus and Enter selects the example", async () => {
  mountModal({ open: true, onClose: () => undefined });
  const user = userEvent.setup();
  const curl = await screen.findByRole("tab", { name: "cURL" });
  const python = screen.getByRole("tab", { name: "Python" });
  await user.click(curl);
  await user.keyboard("{ArrowRight}");
  assert.equal(document.activeElement === python, true);
  assert.equal(curl.getAttribute("aria-selected"), "true");
  assert.match(screen.getByRole("tabpanel").textContent ?? "", /curl '/);
  await user.keyboard("{Enter}");
  assert.equal(python.getAttribute("aria-selected"), "true");
  assert.match(screen.getByRole("tabpanel", { name: "Python" }).textContent ?? "", /import /);
});
