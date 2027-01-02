import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });
const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["settings", "common"]);
const { FeedbackHost, message } = await import("../src/ui-kit/feedback");
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { defaultTerminalSettings } = await import("../src/terminal.ts");
const { default: TerminalCard } = await import("../src/pages/settings/TerminalCard.tsx");

const tTerm = locale.settings.terminal as Record<string, string>;
const original = {
  settings: apiModule.api.settings,
  putSetting: apiModule.api.putSetting,
  securitySettings: apiModule.api.securitySettings,
};

function stub({
  terminal,
  maxMode = "host",
  onPut,
}: {
  terminal?: Record<string, unknown>;
  maxMode?: "off" | "container" | "host";
  onPut?: (key: string, value: unknown) => Promise<void> | void;
}) {
  const puts: Array<{ key: string; value: unknown }> = [];
  apiModule.api.settings = (async () => (terminal !== undefined ? { terminal } : {})) as typeof apiModule.api.settings;
  apiModule.api.securitySettings = (async () => ({
    playground_preview_network: false,
    inference_open_access: false,
    container_host_access: false,
    webterm_max_mode: maxMode,
  })) as typeof apiModule.api.securitySettings;
  apiModule.api.putSetting = async (key: string, value: unknown) => {
    puts.push({ key, value });
    await onPut?.(key, value);
  };
  return { puts };
}

function renderCard() {
  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><FeedbackHost /><TerminalCard /></I18nextProvider>);
  return user;
}

const masterSwitch = () => screen.getByRole("switch", { name: tTerm.enabled });
const hostSwitch = () => screen.getByRole("switch", { name: tTerm.hostEnabled });
const containerSwitch = () => screen.getByRole("switch", { name: tTerm.containerEnabled });
const cidrTextarea = () => screen.getByLabelText(tTerm.allowedCIDRs) as HTMLTextAreaElement;
const saveButton = () => screen.getByRole("button", { name: locale.settings.common.save });
const disabled = (el: HTMLElement) => el.hasAttribute("data-disabled");

afterEach(() => {
  cleanup();
  message.destroy();
  Object.assign(apiModule.api, original);
});
after(() => closeChannels());

test("legacy terminal setting without split switches or allowed_cidrs defaults them to enabled and empty", async () => {
  const api = stub({
    terminal: { enabled: true, idle_timeout_min: 20, grace_sec: 8, max_per_node: 3, max_global: 16 },
  });
  const user = renderCard();
  await waitFor(() => assert.equal((screen.getAllByRole("spinbutton")[0] as HTMLInputElement).value, "20"));
  assert.equal(masterSwitch().getAttribute("aria-checked"), "true");
  assert.equal(hostSwitch().getAttribute("aria-checked"), "true");
  assert.equal(containerSwitch().getAttribute("aria-checked"), "true");
  assert.equal(cidrTextarea().value, "");

  await user.click(saveButton());
  await waitFor(() => assert.equal(api.puts.length, 1));
  assert.deepEqual(api.puts[0], {
    key: "terminal",
    value: {
      enabled: true,
      host_enabled: true,
      container_enabled: true,
      allowed_cidrs: [],
      idle_timeout_min: 20,
      grace_sec: 8,
      max_per_node: 3,
      max_global: 16,
    },
  });
});

test("toggling host/container switches independently and saving multiline/comma allowed_cidrs", async () => {
  const api = stub({
    terminal: { ...defaultTerminalSettings, allowed_cidrs: ["10.0.0.0/8"] },
  });
  const user = renderCard();
  await waitFor(() => assert.equal(cidrTextarea().value, "10.0.0.0/8"));

  await user.click(hostSwitch());
  assert.equal(hostSwitch().getAttribute("aria-checked"), "false");
  assert.equal(containerSwitch().getAttribute("aria-checked"), "true");

  await user.clear(cidrTextarea());
  await user.type(cidrTextarea(), " 10.1.0.0/16 , 192.168.1.5 \n\n 2001:db8::/32 ");
  await user.click(saveButton());
  await waitFor(() => assert.equal(api.puts.length, 1));
  assert.deepEqual(api.puts[0], {
    key: "terminal",
    value: {
      ...defaultTerminalSettings,
      host_enabled: false,
      container_enabled: true,
      allowed_cidrs: ["10.1.0.0/16", "192.168.1.5", "2001:db8::/32"],
    },
  });
  assert.ok(await screen.findByText(tTerm.saved));
});

test("turning master switch off disables target switches; webterm_max_mode=container locks only host switch", async () => {
  stub({ terminal: defaultTerminalSettings, maxMode: "container" });
  const user = renderCard();
  await waitFor(() => assert.ok(disabled(hostSwitch())));
  assert.ok(!disabled(containerSwitch()), "container switch stays editable under max_mode=container");

  await user.click(masterSwitch());
  assert.equal(masterSwitch().getAttribute("aria-checked"), "false");
  assert.ok(disabled(hostSwitch()));
  assert.ok(disabled(containerSwitch()));
});

test("invalid CIDR error from server renders localized TERMINAL_CIDR_INVALID message", async () => {
  stub({
    terminal: defaultTerminalSettings,
    onPut: async () => {
      throw new APIError("TERMINAL_CIDR_INVALID", { entry: "bad-net" }, "invalid CIDR entry: bad-net", 400);
    },
  });
  const user = renderCard();
  await waitFor(() => assert.ok(!disabled(hostSwitch())));
  await user.type(cidrTextarea(), "bad-net");
  await user.click(saveButton());
  const expectedDetail = String(locale.common.apiError.TERMINAL_CIDR_INVALID).replace("{{entry}}", "bad-net");
  assert.ok(await screen.findByText(i18n.t("error.save", { detail: expectedDetail })));
});
