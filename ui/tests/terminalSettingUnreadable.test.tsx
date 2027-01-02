import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";

// The console Switch captures the pointer on press; jsdom has no pointer capture.
Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });

const { i18n, locale } = await createI18n(["settings"]);
const settingsLocale = locale.settings;

const { MemoryRouter, Route, Routes } = await import("react-router-dom");
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const apiModule = await import("../src/api.ts");
const { outboundPolicyApi } = await import("../src/outboundPolicyApi.ts");
const { defaultTerminalSettings } = await import("../src/terminal.ts");
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const SettingsPage = (await import("../src/pages/SettingsPage.tsx")).default;

afterEach(() => {
  cleanup();
  message.destroy();
});

// What GET /api/v1/settings lists for a setting the server cannot read
// (internal/server/api/settings_values.go): the marker in place of its value.
const unreadableTerminal = {
  error: {
    code: "SETTING_JSON_INVALID",
    params: { setting: "terminal" },
    message: "setting \"terminal\" is not valid JSON",
  },
};

function stubAPI(
  settings: Record<string, unknown> | Error,
  onPut?: (key: string, value: unknown) => Promise<void> | void,
) {
  const puts: { key: string; value: unknown }[] = [];
  const original = {
    settings: apiModule.api.settings,
    putSetting: apiModule.api.putSetting,
    securitySettings: apiModule.api.securitySettings,
    mcpStatus: apiModule.api.mcpStatus,
    outbound: outboundPolicyApi.get,
  };
  apiModule.api.settings = async () => {
    if (settings instanceof Error) throw settings;
    return settings as never;
  };
  apiModule.api.putSetting = async (key: string, value: unknown) => {
    puts.push({ key, value });
    await onPut?.(key, value);
  };
  apiModule.api.securitySettings = async () => ({ playground_preview_network: false, inference_open_access: false, container_host_access: false }) as never;
  apiModule.api.mcpStatus = async () => ({ enabled: false, path: "/api/v1/mcp", protocol_version: "", tools: [] }) as never;
  outboundPolicyApi.get = async () => { throw new Error("not under test"); };
  return {
    puts,
    restore: () => {
      apiModule.api.settings = original.settings;
      apiModule.api.putSetting = original.putSetting;
      apiModule.api.securitySettings = original.securitySettings;
      apiModule.api.mcpStatus = original.mcpStatus;
      outboundPolicyApi.get = original.outbound;
    },
  };
}

function renderPage() {
  return render(
    <I18nextProvider i18n={i18n}>
      <FeedbackHost />
      <MemoryRouter initialEntries={["/settings#access"]}>
        <Routes>
          <Route path="*" element={<SettingsPage />} />
        </Routes>
      </MemoryRouter>
    </I18nextProvider>,
  );
}

async function terminalCard() {
  const title = await screen.findByText(settingsLocale.terminal.title as string);
  return title.closest("section") as HTMLElement;
}

async function saveTerminalCard() {
  const card = await terminalCard();
  await userEvent.click(within(card).getByRole("button", { name: settingsLocale.common.save as string }));
}

// Lets the settings read settle before saving, so a merge of whatever it
// returned would already have happened.
async function settled() {
  await waitFor(() => assert.ok(screen.getByText(settingsLocale.terminal.title as string)));
  await new Promise((resolve) => setTimeout(resolve, 0));
}

// What the card shows of a policy: the master switch and the four limits in order.
async function shownPolicy() {
  const card = await terminalCard();
  return {
    enabled: within(card).getByRole("switch", { name: settingsLocale.terminal.enabled as string }).getAttribute("aria-checked") === "true",
    limits: within(card).getAllByRole("spinbutton").map((input) => (input as HTMLInputElement).value),
  };
}

const defaultsShown = {
  enabled: defaultTerminalSettings.enabled,
  limits: [defaultTerminalSettings.idle_timeout_min, defaultTerminalSettings.grace_sec, defaultTerminalSettings.max_per_node, defaultTerminalSettings.max_global].map(String),
};

test("an unreadable terminal setting shows the defaults and saving writes them in its place", async () => {
  const stub = stubAPI({ terminal: unreadableTerminal, orphan_cleanup: false });
  try {
    renderPage();
    await settled();
    assert.deepEqual(await shownPolicy(), defaultsShown);
    await saveTerminalCard();
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.equal(stub.puts[0].key, "terminal");
    // The body is the policy alone: an "error" key would be refused by the
    // server's strict decode, leaving the setting unrepairable from here.
    assert.deepEqual(stub.puts[0].value, defaultTerminalSettings);
  } finally {
    stub.restore();
  }
});

test("a readable terminal setting is shown and saved as stored", async () => {
  const stored = { enabled: false, host_enabled: false, container_enabled: true, allowed_cidrs: ["10.0.0.0/8"], idle_timeout_min: 30, grace_sec: 10, max_per_node: 2, max_global: 8 };
  const stub = stubAPI({ terminal: stored });
  try {
    renderPage();
    const title = await screen.findByText(settingsLocale.terminal.title as string);
    const card = title.closest("section") as HTMLElement;
    await waitFor(() => assert.equal(within(card).getByRole("switch", { name: settingsLocale.terminal.enabled as string }).getAttribute("aria-checked"), "false"));
    await saveTerminalCard();
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.deepEqual(stub.puts[0].value, stored);
  } finally {
    stub.restore();
  }
});

// Values the server lists as they are stored but that are not a policy
// object (a direct database edit): spreading them would add keys such as
// "0", "1", "2" that the server's strict decode refuses on save.
for (const [name, value] of [["a string", "abc"], ["an array", ["x", "y"]], ["a number", 7], ["null", null]] as const) {
  test(`a terminal setting that is ${name} shows the defaults and saving writes them`, async () => {
    const stub = stubAPI({ terminal: value });
    try {
      renderPage();
      await settled();
      assert.deepEqual(await shownPolicy(), defaultsShown);
      await saveTerminalCard();
      await waitFor(() => assert.equal(stub.puts.length, 1));
      assert.deepEqual(stub.puts[0], { key: "terminal", value: defaultTerminalSettings });
    } finally {
      stub.restore();
    }
  });
}

test("with no terminal setting stored the card shows the defaults", async () => {
  const stub = stubAPI({ orphan_cleanup: true });
  try {
    renderPage();
    await settled();
    assert.deepEqual(await shownPolicy(), defaultsShown);
    await saveTerminalCard();
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.deepEqual(stub.puts[0].value, defaultTerminalSettings);
  } finally {
    stub.restore();
  }
});

test("when the settings cannot be read the card still offers the defaults and saves them", async () => {
  const stub = stubAPI(new Error("settings unavailable"));
  try {
    renderPage();
    await settled();
    assert.deepEqual(await shownPolicy(), defaultsShown);
    await saveTerminalCard();
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.deepEqual(stub.puts[0].value, defaultTerminalSettings);
  } finally {
    stub.restore();
  }
});

test("the terminal card saves from the keyboard", async () => {
  const stored = { ...defaultTerminalSettings, enabled: true, idle_timeout_min: 60, grace_sec: 6, max_per_node: 4, max_global: 32 };
  const stub = stubAPI({ terminal: stored });
  try {
    renderPage();
    const card = await terminalCard();
    await waitFor(() => assert.equal((within(card).getAllByRole("spinbutton")[0] as HTMLInputElement).value, "60"));
    // Switch the terminal off with the space key, then save with Enter.
    const masterSwitch = within(card).getByRole("switch", { name: settingsLocale.terminal.enabled as string });
    masterSwitch.focus();
    await userEvent.keyboard(" ");
    await waitFor(() => assert.equal(masterSwitch.getAttribute("aria-checked"), "false"));
    within(card).getByRole("button", { name: settingsLocale.common.save as string }).focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.deepEqual(stub.puts[0], { key: "terminal", value: { ...stored, enabled: false } });
  } finally {
    stub.restore();
  }
});

test("editing terminal limits clamps out-of-range values, restores min on clear, prevents duplicate submit and announces success", async () => {
  let finishSave!: () => void;
  const stub = stubAPI(
    { terminal: defaultTerminalSettings },
    () => new Promise<void>((resolve) => { finishSave = resolve; }),
  );
  try {
    renderPage();
    await settled();
    const card = await terminalCard();
    const idleInput = within(card).getByRole("spinbutton", { name: settingsLocale.terminal.idle as string }) as HTMLInputElement;
    const graceInput = within(card).getByRole("spinbutton", { name: settingsLocale.terminal.grace as string }) as HTMLInputElement;
    const nodeLimitInput = within(card).getByRole("spinbutton", { name: settingsLocale.terminal.nodeLimit as string }) as HTMLInputElement;

    // Clearing and typing a new number works without jumping to min mid-edit.
    await userEvent.clear(idleInput);
    assert.equal(idleInput.value, "");
    await userEvent.type(idleInput, "45");
    await userEvent.tab();
    assert.equal(idleInput.value, "45");

    // Leaving a cleared field restores its minimum (1).
    await userEvent.clear(graceInput);
    await userEvent.tab();
    assert.equal(graceInput.value, "1");

    // Typing past max clamps on blur.
    await userEvent.clear(nodeLimitInput);
    await userEvent.type(nodeLimitInput, "999");
    await userEvent.tab();
    assert.equal(nodeLimitInput.value, "64");

    const saveBtn = within(card).getByRole("button", { name: settingsLocale.common.save as string }) as HTMLButtonElement;
    await userEvent.click(saveBtn);
    await waitFor(() => assert.equal(stub.puts.length, 1));
    assert.equal(saveBtn.disabled, true);
    assert.equal(saveBtn.getAttribute("aria-busy"), "true");
    await userEvent.click(saveBtn);
    assert.equal(stub.puts.length, 1, "clicking save while in flight does not send a second request");

    finishSave();
    assert.ok(await screen.findByText(settingsLocale.terminal.saved as string));
    await waitFor(() => assert.equal(saveBtn.disabled, false));
    assert.deepEqual(stub.puts[0], {
      key: "terminal",
      value: { ...defaultTerminalSettings, idle_timeout_min: 45, grace_sec: 1, max_per_node: 64 },
    });
  } finally {
    stub.restore();
  }
});

test("a failed terminal save shows the error toast and keeps the edited values", async () => {
  const stub = stubAPI(
    { terminal: defaultTerminalSettings },
    async () => { throw new Error("permission denied"); },
  );
  try {
    renderPage();
    await settled();
    const card = await terminalCard();
    const toggle = within(card).getByRole("switch", { name: settingsLocale.terminal.enabled as string });
    await userEvent.click(toggle);
    assert.equal(toggle.getAttribute("aria-checked"), "false");

    const saveBtn = within(card).getByRole("button", { name: settingsLocale.common.save as string }) as HTMLButtonElement;
    await userEvent.click(saveBtn);
    assert.ok(await screen.findByText(i18n.t("error.save", { detail: "permission denied" })));
    await waitFor(() => assert.equal(saveBtn.disabled, false));
    assert.equal(toggle.getAttribute("aria-checked"), "false");
  } finally {
    stub.restore();
  }
});

test("terminal shutdown effects are visible and reconnection details appear on hover", async () => {
  const stub = stubAPI({ terminal: defaultTerminalSettings });
  try {
    renderPage();
    const card = within(await terminalCard());
    const hint = card.getByText(settingsLocale.terminal.enabledHint as string);
    const help = settingsLocale.terminal.enabledHelp as string;
    assert.equal(Boolean(screen.queryByText(help)), false);
    await userEvent.hover(within(hint).getByRole("button"));
    await waitFor(() => assert.ok(screen.getAllByRole("tooltip").some((tip) => tip.textContent === help)));
  } finally {
    stub.restore();
  }
});

test("toggling terminal access preserves null limits from the server", async () => {
  const stored = { ...defaultTerminalSettings, enabled: true, idle_timeout_min: null };
  const stub = stubAPI({ terminal: stored });
  try {
    renderPage();
    await waitFor(async () => assert.equal((await shownPolicy()).limits[0], ""));
    await userEvent.click(within(await terminalCard()).getByRole("switch", { name: settingsLocale.terminal.enabled as string }));
    await saveTerminalCard();
    await waitFor(() => assert.deepEqual(stub.puts[0]?.value, { ...stored, enabled: false }));
  } finally {
    stub.restore();
  }
});

test("an incomplete exponent leaves the last terminal timeout intact", async () => {
  const stored = { ...defaultTerminalSettings, idle_timeout_min: 15 };
  const stub = stubAPI({ terminal: stored });
  try {
    renderPage();
    await settled();
    const idle = within(await terminalCard()).getAllByRole("spinbutton")[0] as HTMLInputElement;
    await userEvent.click(idle);
    Object.defineProperty(idle.validity, "badInput", { configurable: true, get: () => idle.value === "" });
    fireEvent.input(idle, { target: { value: "15e" } });
    await saveTerminalCard();
    assert.equal(idle.value, "15");
    assert.deepEqual(stub.puts[0]?.value, stored);
  } finally {
    stub.restore();
  }
});
