import { dom, createI18n } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { list } from "./helpers/listPage.ts";

// The console Switch captures the pointer on press; jsdom has no pointer capture or Web Animations API.
Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });
if (!("getAnimations" in dom.window.Element.prototype)) {
  Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
}

const { i18n, locale } = await createI18n(["settings", "common"], "en");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const AICard = (await import("../src/pages/settings/AIConfigCard.tsx")).default;
const AIConfigModal = (await import("../src/pages/settings/AIConfigModal.tsx")).default;

const ai = locale.settings.ai as Record<string, any>;
const common = locale.settings.common as Record<string, any>;
const commonActions = locale.common.actions as Record<string, string>;
const errorText = locale.settings.error as Record<string, any>;

/** stored is one service as the API lists it, with no key. */
function stored(overrides: Record<string, unknown> = {}) {
  return {
    id: 1,
    name: "primary",
    preset: "deepseek",
    base_url: "https://api.deepseek.com/v1",
    model: "deepseek-v4-flash",
    is_default: true,
    proxy_mode: "management" as const,
    image_input: false,
    ...overrides,
  };
}

/** DICTIONARY is GET /api/v1/ai/presets as the server answers it. */
const DICTIONARY = {
  presets: [
    { name: "deepseek", base_url: "https://api.deepseek.com", model: "deepseek-flash", image_input: true },
    { name: "bailian", base_url: "https://dashscope.aliyuncs.com/compatible-mode/v1", model: "qwen-plus", image_input: false },
    { name: "siliconflow", base_url: "https://api.siliconflow.cn/v1", model: "deepseek-ai/DeepSeek-V3", image_input: false },
    { name: "openrouter", base_url: "https://openrouter.ai/api/v1", model: "deepseek/deepseek-chat", image_input: false },
    { name: "poe", base_url: "https://api.poe.com/v1", model: "GPT-5", image_input: true },
    { name: "aiapi-network", base_url: "https://api.aiapi.network/v1", model: "glm-5.3-flash", image_input: false },
    { name: "custom", base_url: "", model: "", image_input: false },
  ],
  proxy_modes: ["management", "direct", "custom"] as ("management" | "direct" | "custom")[],
};

/** stubAPI replaces the AI calls and records what the card sent. */
function stubAPI(rows: ReturnType<typeof stored>[]) {
  const original = {
    aiConfigs: api.aiConfigs,
    updateAIConfig: api.updateAIConfig,
    createAIConfig: api.createAIConfig,
    deleteAIConfig: api.deleteAIConfig,
    testAIConfig: api.testAIConfig,
    aiPresets: api.aiPresets,
  };
  const calls: {
    created: Record<string, unknown>[];
    deleted: number[];
  } = { created: [], deleted: [] };
  let current = rows;
  api.aiConfigs = async () => list(current);
  api.aiPresets = async () => DICTIONARY;
  api.createAIConfig = async (body) => {
    calls.created.push(body as unknown as Record<string, unknown>);
    return stored(body as unknown as Record<string, unknown>);
  };
  api.deleteAIConfig = async (id) => {
    calls.deleted.push(id);
    current = current.filter((row) => row.id !== id);
    return { status: "deleted" };
  };
  api.testAIConfig = async (body) => {
    return { outcome: "ok", base_url: (body as { base_url: string }).base_url, latency_ms: 12 };
  };
  return {
    calls,
    restore: () => Object.assign(api, original),
  };
}

const fakes: { restore(): void }[] = [];
afterEach(() => {
  cleanup();
  message.destroy();
  while (fakes.length) fakes.pop()!.restore();
});

function renderCard() {
  return render(
    <I18nextProvider i18n={i18n}>
      <FeedbackHost />
      <AICard />
    </I18nextProvider>,
  );
}

async function openAdd(fake: ReturnType<typeof stubAPI>) {
  fakes.push(fake);
  renderCard();
  const user = userEvent.setup({ document: dom.window.document });
  await screen.findByText(ai.empty);
  await user.click(screen.getByRole("button", { name: common.add }));
  const dialog = await screen.findByRole("dialog");
  await within(dialog).findByLabelText(ai.name);
  return { user, dialog };
}

test("cancelling delete confirmation by button or Escape keeps the service", async () => {
  const fake = stubAPI([stored({ id: 1, name: "primary", is_default: true })]);
  fakes.push(fake);
  renderCard();
  const user = userEvent.setup({ document: dom.window.document });
  await screen.findByText("primary");

  await user.click(screen.getByRole("button", { name: common.delete }));
  const confirmPrompt = ai.deleteConfirm.replace("{{name}}", "primary");
  const popover = (await screen.findByText(confirmPrompt)).closest("[data-slot=popover-content]") as HTMLElement;
  await user.click(within(popover).getByRole("button", { name: common.cancel }));
  await waitFor(() => assert.equal(Boolean(screen.queryByText(confirmPrompt)), false));
  assert.deepEqual(fake.calls.deleted, []);
  assert.ok(screen.getByText("primary"));

  const deleteTrigger = screen.getByRole("button", { name: common.delete });
  deleteTrigger.focus();
  await user.keyboard("{Enter}");
  await screen.findByText(confirmPrompt);
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(Boolean(screen.queryByText(confirmPrompt)), false));
  assert.deepEqual(fake.calls.deleted, []);
  assert.ok(screen.getByText("primary"));
});

test("a failed delete shows the error message and keeps the row", async () => {
  const fake = stubAPI([stored({ id: 1, name: "primary", is_default: true })]);
  api.deleteAIConfig = async (id) => {
    fake.calls.deleted.push(id);
    throw new Error("backend unavailable");
  };
  fakes.push(fake);
  renderCard();
  const user = userEvent.setup({ document: dom.window.document });
  await screen.findByText("primary");

  await user.click(screen.getByRole("button", { name: common.delete }));
  const confirmPrompt = ai.deleteConfirm.replace("{{name}}", "primary");
  const popover = (await screen.findByText(confirmPrompt)).closest("[data-slot=popover-content]") as HTMLElement;
  await user.click(within(popover).getByRole("button", { name: common.delete }));

  await waitFor(() => assert.deepEqual(fake.calls.deleted, [1]));
  assert.ok(await screen.findByText(errorText.delete.replace("{{detail}}", "backend unavailable")));
  await waitFor(() => assert.equal(Boolean(screen.queryByText(confirmPrompt)), false));
  assert.ok(screen.getByText("primary"));
});

test("while a delete is in flight, confirmation stays locked and ignores duplicate submits", async () => {
  const fake = stubAPI([stored({ id: 1, name: "primary", is_default: true })]);
  let resolveDelete!: () => void;
  let deleteCalls = 0;
  const origDelete = api.deleteAIConfig;
  api.deleteAIConfig = async (id) => {
    deleteCalls++;
    await new Promise<void>((resolve) => { resolveDelete = resolve; });
    return origDelete(id);
  };
  fakes.push(fake);
  renderCard();
  const user = userEvent.setup({ document: dom.window.document });
  await screen.findByText("primary");

  await user.click(screen.getByRole("button", { name: common.delete }));
  const confirmPrompt = ai.deleteConfirm.replace("{{name}}", "primary");
  const popover = (await screen.findByText(confirmPrompt)).closest("[data-slot=popover-content]") as HTMLElement;
  const confirmBtn = within(popover).getByRole("button", { name: common.delete }) as HTMLButtonElement;
  const cancelBtn = within(popover).getByRole("button", { name: common.cancel }) as HTMLButtonElement;

  await user.click(confirmBtn);
  await waitFor(() => assert.equal(deleteCalls, 1));
  assert.equal(confirmBtn.disabled, true);
  assert.equal(confirmBtn.getAttribute("aria-busy"), "true");
  assert.equal(cancelBtn.disabled, true);

  await user.click(confirmBtn);
  assert.equal(deleteCalls, 1);
  await user.keyboard("{Escape}");
  assert.ok(screen.getByText(confirmPrompt));

  resolveDelete();
  assert.ok(await screen.findByText(ai.deleted));
  await waitFor(() => assert.equal(Boolean(screen.queryByText("primary")), false));
});

test("cancelling the service dialog by button or Escape discards the draft and resets on reopen", async () => {
  const fake = stubAPI([]);
  const { user, dialog } = await openAdd(fake);
  await user.type(within(dialog).getByLabelText(ai.name), "draft-name");
  await user.click(within(dialog).getByRole("button", { name: ai.test }));
  assert.ok(await within(dialog).findByText(ai.testOk));

  await user.click(within(dialog).getByRole("button", { name: common.cancel }));
  await waitFor(() => assert.equal(Boolean(screen.queryByRole("dialog")), false));
  assert.equal(fake.calls.created.length, 0);

  await user.click(screen.getByRole("button", { name: common.add }));
  const reopened = await screen.findByRole("dialog");
  const name = (await within(reopened).findByLabelText(ai.name)) as HTMLInputElement;
  assert.equal(name.value, "");
  assert.equal(Boolean(within(reopened).queryByText(ai.testOk)), false);

  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(Boolean(screen.queryByRole("dialog")), false));
  assert.equal(fake.calls.created.length, 0);
});

test("failed add, edit and connection test requests show an error and keep the dialog open", async () => {
  const fake = stubAPI([]);
  api.createAIConfig = async () => {
    throw new Error("duplicate service name");
  };
  api.testAIConfig = async () => {
    throw new Error("session expired");
  };
  const { user, dialog } = await openAdd(fake);
  await user.type(within(dialog).getByLabelText(ai.name), "fresh");
  await user.type(within(dialog).getByLabelText(ai.upstreamKey), "sk-fresh");

  await user.click(within(dialog).getByRole("button", { name: ai.test }));
  assert.ok(await screen.findByText(errorText.save.replace("{{detail}}", "session expired")));
  assert.ok(screen.getByRole("dialog"));

  await user.click(within(dialog).getByRole("button", { name: common.add }));
  assert.ok(await screen.findByText(errorText.add.replace("{{detail}}", "duplicate service name")));
  assert.equal((within(dialog).getByLabelText(ai.name) as HTMLInputElement).value, "fresh");
  assert.ok(screen.getByRole("dialog"));

  cleanup();
  message.destroy();
  const editFake = stubAPI([stored()]);
  fakes.push(editFake);
  api.updateAIConfig = async () => {
    throw new Error("write failed");
  };
  renderCard();
  await screen.findByText("primary");
  await user.click(screen.getByRole("button", { name: common.edit }));
  const editDialog = await screen.findByRole("dialog");
  const editName = (await within(editDialog).findByLabelText(ai.name)) as HTMLInputElement;
  await user.clear(editName);
  await user.type(editName, "renamed");
  await user.click(within(editDialog).getByRole("button", { name: common.save }));
  assert.ok(await screen.findByText(errorText.update.replace("{{detail}}", "write failed")));
  assert.equal((within(editDialog).getByLabelText(ai.name) as HTMLInputElement).value, "renamed");
  assert.ok(screen.getByRole("dialog"));
});

test("while a service save is in flight, dismissal is locked and duplicate submits are ignored", async () => {
  const fake = stubAPI([]);
  let resolveCreate!: () => void;
  let createCalls = 0;
  const origCreate = api.createAIConfig;
  api.createAIConfig = async (body) => {
    createCalls++;
    await new Promise<void>((resolve) => {
      resolveCreate = resolve;
    });
    return origCreate(body);
  };
  const { user, dialog } = await openAdd(fake);
  await user.type(within(dialog).getByLabelText(ai.name), "in-flight");
  await user.type(within(dialog).getByLabelText(ai.upstreamKey), "sk-flight");

  const submitBtn = within(dialog).getByRole("button", { name: common.add }) as HTMLButtonElement;
  const cancelBtn = within(dialog).getByRole("button", { name: common.cancel }) as HTMLButtonElement;
  const closeBtn = within(dialog).getByRole("button", { name: commonActions.close }) as HTMLButtonElement;

  await user.click(submitBtn);
  await waitFor(() => assert.equal(createCalls, 1));
  assert.equal(submitBtn.disabled, true);
  assert.equal(submitBtn.getAttribute("aria-busy"), "true");
  assert.equal(cancelBtn.disabled, true);
  assert.equal(closeBtn.disabled, true);

  await user.click(submitBtn);
  assert.equal(createCalls, 1);
  await user.keyboard("{Escape}");
  assert.ok(screen.getByRole("dialog"));

  resolveCreate();
  assert.ok(await screen.findByText(ai.added));
  await waitFor(() => assert.equal(Boolean(screen.queryByRole("dialog")), false));
});

test("rerendering an open edit dialog with a fresh object reference preserves unsaved edits", async () => {
  const fake = stubAPI([stored()]);
  fakes.push(fake);
  const first = stored({ id: 1, name: "primary" });
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <FeedbackHost />
      <AIConfigModal open editing={first} onClose={() => {}} onDone={() => {}} />
    </I18nextProvider>,
  );
  const user = userEvent.setup({ document: dom.window.document });
  const dialog = await screen.findByRole("dialog");
  const name = (await within(dialog).findByLabelText(ai.name)) as HTMLInputElement;
  assert.equal(name.value, "primary");
  await user.clear(name);
  await user.type(name, "unsaved-edit");
  assert.equal(name.value, "unsaved-edit");

  const refreshed = stored({ id: 1, name: "primary" });
  rerender(
    <I18nextProvider i18n={i18n}>
      <FeedbackHost />
      <AIConfigModal open editing={refreshed} onClose={() => {}} onDone={() => {}} />
    </I18nextProvider>,
  );
  assert.equal((within(dialog).getByLabelText(ai.name) as HTMLInputElement).value, "unsaved-edit");
});

test("truncated names and models can be focused to read their suffixes", async () => {
  const name = "n".repeat(60) + "-primary";
  const model = "m".repeat(60) + "-v2";
  const prototype = dom.window.HTMLElement.prototype;
  const previous = Object.getOwnPropertyDescriptor(prototype, "scrollWidth");
  Object.defineProperty(prototype, "scrollWidth", { configurable: true, get() {
    return this.textContent === name || this.textContent === model ? 480 : 0;
  } });
  try {
    fakes.push(stubAPI([stored({ name, model })]));
    renderCard();
    for (const text of [name, model]) {
      const cell = await screen.findByText(text);
      assert.equal(cell.tabIndex, 0);
      cell.focus();
      assert.ok(document.activeElement === cell);
    }
  } finally {
    if (previous) Object.defineProperty(prototype, "scrollWidth", previous);
    else Reflect.deleteProperty(prototype, "scrollWidth");
  }
});
