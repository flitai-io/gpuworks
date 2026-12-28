import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React, { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import type { ExtraParameterPreset, ParameterDefinition, ParameterState, StreamOptionDefinition } from "../src/pages/playground/types.ts";

const { i18n, locale } = await createI18n(["playground", "common"]);
const { cleanup, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { buildChatBody } = await import("../src/pages/playground/api.ts");
const { historyMessages } = await import("../src/pages/playground/conversations/history.ts");
const { initialParameterState } = await import("../src/pages/playground/ParametersPanel.tsx");
const ParametersPanel = (await import("../src/pages/playground/ParametersPanel.tsx")).default;

afterEach(() => cleanup());

// The server owns which chat-template field stops thinking, so the panel only
// reads the preset it is given: a value means the preset can be honored for the
// selected deployment, its absence means it cannot.
const lowEffort: ExtraParameterPreset = {
  key: "low_reasoning_effort",
  label: { en: "Low Reasoning Effort", zh: "低推理强度" },
  value: { reasoning_effort: "low" },
};
const qwenDisable: ExtraParameterPreset = {
  key: "disable_thinking",
  label: { en: "Disable Thinking", zh: "关闭思考" },
  applies_when: "qwen3",
  value: { chat_template_kwargs: { enable_thinking: false } },
};
const deepseekDisable: ExtraParameterPreset = {
  key: "disable_thinking",
  label: { en: "Disable Thinking", zh: "关闭思考" },
  applies_when: "deepseek-v4",
  value: { chat_template_kwargs: { thinking: false } },
};
// What the server serves for a model no declared family covers: the same
// button, no value, and the parameters the reader can add by hand.
const unavailableText = 'Add the parameter yourself under Extra Parameters, for example {"chat_template_kwargs":{"enable_thinking":false}}, {"chat_template_kwargs":{"thinking":false}}.';
const unsupportedDisable: ExtraParameterPreset = {
  key: "disable_thinking",
  label: { en: "Disable Thinking", zh: "关闭思考" },
  unavailable: { en: unavailableText, zh: "请在「额外参数」中自行加入。" },
};

function Harness({
  definitions = [],
  presets,
  streamOptions = [],
  extraJSON = "",
  model = "served-model",
}: {
  definitions?: ParameterDefinition[];
  presets: ExtraParameterPreset[];
  streamOptions?: StreamOptionDefinition[];
  extraJSON?: string;
  model?: string;
}) {
  const [value, setValue] = useState<ParameterState>({ ...initialParameterState(definitions, streamOptions), extraJSON });
  let request = "";
  try {
    const messages = historyMessages({
      id: "column",
      model,
      parameters: value,
      messages: [{ id: "user-1", role: "user", content: "hi" }],
    });
    request = JSON.stringify(buildChatBody(model, messages, value, streamOptions));
  } catch (error) {
    request = (error as Error).message;
  }
  return (
    <I18nextProvider i18n={i18n}>
      <ParametersPanel definitions={definitions} presets={presets} streamOptions={streamOptions} value={value} onChange={setValue} />
      <pre data-testid="request">{request}</pre>
    </I18nextProvider>
  );
}

test("a declared family enables the switch and its preset carries the family key", async () => {
  for (const [preset, expected] of [[qwenDisable, { enable_thinking: false }], [deepseekDisable, { thinking: false }]] as const) {
    const user = userEvent.setup();
    const { unmount } = render(<Harness presets={[lowEffort, preset]} extraJSON={'{\n  "chat_template_kwargs": {"existing": true}\n}'} />);
    const button = screen.getByRole("button", { name: "Disable Thinking" }) as HTMLButtonElement;
    assert.equal(button.disabled, false);
    assert.equal(button.getAttribute("aria-label"), "Disable Thinking");
    assert.equal(button.getAttribute("title"), null);
    await user.click(button);
    const body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
    // The switch is inside chat_template_kwargs (a top-level field is accepted
    // and ignored by vLLM) and the sibling template kwargs survive the merge.
    assert.deepEqual(body.chat_template_kwargs, { existing: true, ...expected });
    for (const key of Object.keys(expected)) assert.equal(body[key], undefined);
    unmount();
    cleanup();
  }
});

test("a model the server cannot cover keeps the switch off and names the parameter to add", async () => {
  const user = userEvent.setup();
  render(<Harness presets={[lowEffort, unsupportedDisable]} extraJSON='{"seed": 1}' />);
  const button = screen.getByRole("button", { name: /Disable Thinking/ }) as HTMLButtonElement;
  assert.equal(button.disabled, true);
  const label = button.getAttribute("aria-label") || "";
  // The text must not claim thinking cannot be stopped: it names both
  // chat-template parameters a user can send by hand.
  assert.match(label, /chat_template_kwargs/);
  assert.match(label, /"enable_thinking":false/);
  assert.match(label, /"thinking":false/);
  assert.doesNotMatch(label, /w(ill|ould) not stop|cannot/i);
  await user.click(button);
  const body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
  assert.equal(body.chat_template_kwargs, undefined);
  assert.equal(body.seed, 1);
  assert.equal((screen.getByRole("textbox", { name: locale.playground.parameters.extra }) as HTMLTextAreaElement).value, '{"seed": 1}');
  // A preset that is a plain example is still applicable.
  assert.equal((screen.getByRole("button", { name: "Low Reasoning Effort" }) as HTMLButtonElement).disabled, false);
});

test("an invalid extra parameter document is left unchanged and recovers after fixing JSON", async () => {
  const user = userEvent.setup();
  render(<Harness presets={[qwenDisable]} extraJSON="[1, 2]" />);
  await user.click(screen.getByRole("button", { name: "Disable Thinking" }));
  assert.match(screen.getByRole("alert").textContent || "", /JSON object/);
  assert.equal((screen.getByRole("textbox", { name: locale.playground.parameters.extra }) as HTMLTextAreaElement).value, "[1, 2]");

  const extra = screen.getByRole("textbox", { name: locale.playground.parameters.extra }) as HTMLTextAreaElement;
  await user.clear(extra);
  await user.click(screen.getByRole("button", { name: "Disable Thinking" }));
  assert.equal(screen.queryByRole("alert"), null);
  const body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
  assert.deepEqual(body.chat_template_kwargs, { enable_thinking: false });
});

test("parameter checkboxes toggle inputs, clamp numbers, and update system prompt and stream options", async () => {
  const definitions: ParameterDefinition[] = [
    { name: "temperature", label: { en: "Temperature" }, kind: "number", minimum: 0, maximum: 2, step: 0.1, default: 0.7 },
    { name: "max_tokens", label: { en: "Max tokens" }, kind: "integer", minimum: 1, maximum: 4096, step: 1, default: 256 },
    { name: "stop", label: { en: "Stop sequence" }, kind: "string", default: "" },
  ];
  const streamOptions: StreamOptionDefinition[] = [
    { name: "include_usage", label: { en: "Include usage" }, description: { en: "Report final token counts." }, default: true },
    { name: "continuous_usage_stats", label: { en: "Continuous usage" }, description: { en: "Emit usage on every chunk." }, default: true, requires: "include_usage" },
  ];
  const user = userEvent.setup();
  render(<Harness definitions={definitions} presets={[unsupportedDisable]} streamOptions={streamOptions} />);

  const systemPrompt = screen.getByRole("textbox", { name: "System prompt" }) as HTMLTextAreaElement;
  await user.type(systemPrompt, "Be concise");
  let body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
  assert.deepEqual(body.messages, [{ role: "system", content: "Be concise" }, { role: "user", content: "hi" }]);
  await user.clear(systemPrompt);
  body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
  assert.deepEqual(body.messages, [{ role: "user", content: "hi" }]);

  const tempToggle = screen.getByRole("checkbox", { name: "Temperature" });
  const tempInput = screen.getByRole("spinbutton", { name: "Temperature" }) as HTMLInputElement;
  const tokensToggle = screen.getByRole("checkbox", { name: "Max tokens" });
  const tokensInput = screen.getByRole("spinbutton", { name: "Max tokens" }) as HTMLInputElement;
  const stopToggle = screen.getByRole("checkbox", { name: "Stop sequence" });
  const stopInput = screen.getByRole("textbox", { name: "Stop sequence" }) as HTMLInputElement;

  assert.equal(tempInput.disabled, true);
  assert.equal(tempInput.value, "0.7");
  assert.equal(tokensInput.disabled, true);
  assert.equal(tokensInput.value, "256");
  assert.equal(stopInput.disabled, true);

  // Space toggles checkbox and enables the numeric input.
  tempToggle.focus();
  await user.keyboard(" ");
  assert.equal(tempToggle.getAttribute("aria-checked"), "true");
  assert.equal(tempInput.disabled, false);
  await user.clear(tempInput);
  await user.type(tempInput, "5{Enter}");
  assert.equal(tempInput.value, "2");

  await user.click(tokensToggle);
  await user.clear(tokensInput);
  await user.type(tokensInput, "12.6");
  await user.tab();
  assert.equal(tokensInput.value, "13");

  await user.click(stopToggle);
  await user.type(stopInput, "END");

  body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
  assert.equal(body.temperature, 2);
  assert.equal(body.max_tokens, 13);
  assert.equal(body.stop, "END");

  // Unchecking removes the parameter and disables the input again.
  await user.click(tempToggle);
  assert.equal(tempInput.disabled, true);
  body = JSON.parse(screen.getByTestId("request").textContent || "") as Record<string, unknown>;
  assert.equal("temperature" in body, false);

  // HelpTip next to a stream option stays outside the checkbox label and does not toggle it.
  const usageToggle = screen.getByRole("checkbox", { name: "Include usage" });
  const continuousToggle = screen.getByRole("checkbox", { name: "Continuous usage" });
  const helpButtons = screen.getAllByRole("button", { name: locale.common.helpTip.label });
  assert.equal(helpButtons.length, 2);
  await user.click(helpButtons[0]);
  assert.equal(usageToggle.getAttribute("aria-checked"), "true");
  await user.click(usageToggle);
  assert.equal(continuousToggle.getAttribute("aria-checked"), "false");
  assert.equal(continuousToggle.getAttribute("aria-disabled"), "true");
});

test("each comparison label focuses the corresponding column", async () => {
  const user = userEvent.setup();
  render(<><Harness presets={[]} /><Harness presets={[]} /></>);
  for (const label of ["System prompt", locale.playground.parameters.extra]) {
    await user.click(screen.getAllByText(label)[1]);
    assert.equal(document.activeElement === screen.getAllByRole("textbox")[label === "System prompt" ? 2 : 3], true);
  }
});

test("an out-of-range draft does not enter a conversation before commit", async () => {
  const user = userEvent.setup();
  render(<Harness presets={[]} definitions={[
    { name: "temperature", label: { en: "Temperature" }, kind: "number", minimum: 0, maximum: 2, default: 0.7 },
  ]} />);
  await user.click(screen.getByRole("checkbox", { name: "Temperature" }));
  const input = screen.getByRole("spinbutton") as HTMLInputElement;
  await user.click(input);
  input.select();
  await user.keyboard("9");
  const temperature = () => JSON.parse(screen.getByTestId("request").textContent!).temperature;
  assert.equal(input.value, "9");
  assert.equal(temperature(), 0.7);
  await user.tab();
  assert.equal(temperature(), 2);
});
