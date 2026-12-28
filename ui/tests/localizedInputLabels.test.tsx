import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React, { useState } from "react";
import { I18nextProvider } from "react-i18next";
import type { InputField } from "../src/inferenceApi.ts";
import { createI18n, dom } from "./helpers/dom.ts";

void dom;
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: InputsForm } = await import("../src/pages/playground/InputsForm.tsx");
afterEach(() => cleanup());

for (const language of ["zh", "en"] as const) {
  test(`imported regional labels render in ${language} while request input names stay unchanged`, async () => {
    const { i18n } = await createI18n(["playground"], language);
    const fields = JSON.parse(`[
      {"name":"ref_audio","kind":"audio","encoding":"data_url","label":{"en":"Reference audio","zh-CN":"参考音频"}},
      {"name":"ref_text","kind":"text","label":{"en":"Reference text","zh_TW":"參考文字"}},
      {"name":"custom_note","kind":"text"}
    ]`) as InputField[];
    const changes: Record<string, unknown> = {};
    render(<I18nextProvider i18n={i18n}><InputsForm fields={fields} values={{}} onChange={(name, value) => { changes[name] = value; }} /></I18nextProvider>);
    assert.equal((screen.getByLabelText(language === "zh" ? "参考音频" : "Reference audio") as HTMLInputElement).type, "file");
    const transcript = screen.getByRole("textbox", { name: language === "zh" ? "參考文字" : "Reference text" });
    fireEvent.change(transcript, { target: { value: "Reference transcript" } });
    assert.deepEqual(changes, { ref_text: "Reference transcript" });
    assert.ok(screen.getByRole("textbox", { name: "custom_note" }));
  });
}

test("InputsForm handles number, select, pending select, json, and file kinds with keyboard and clearing", async () => {
  const { i18n, locale } = await createI18n(["playground"], "en");
  const fields: InputField[] = [
    { name: "speed", kind: "number", label: { en: "Speed" }, required: true },
    { name: "voice", kind: "select", label: { en: "Voice" }, options: ["alice", "bob"] },
    { name: "pending_voice", kind: "select", label: { en: "Pending voice" } },
    { name: "extra", kind: "json", label: { en: "Extra JSON" } },
    { name: "cover", kind: "image", label: { en: "Cover image" } },
    { name: "attachment", kind: "file", label: { en: "Attachment" } },
  ];
  const seen: Array<[string, unknown]> = [];
  function Host() {
    const [values, setValues] = useState<Record<string, unknown>>({ speed: 1.5, extra: { ok: true } });
    return (
      <I18nextProvider i18n={i18n}>
        <InputsForm
          fields={fields}
          values={values}
          onChange={(name, value) => {
            seen.push([name, value]);
            setValues((current) => ({ ...current, [name]: value }));
          }}
        />
      </I18nextProvider>
    );
  }

  const user = userEvent.setup({ document: dom.window.document });
  render(<Host />);

  // Required asterisk renders beside the label while aria-label stays clean.
  assert.ok(screen.getByText("Speed *"));
  const speed = screen.getByRole("spinbutton", { name: "Speed" }) as HTMLInputElement;
  assert.equal(speed.value, "1.5");
  await user.clear(speed);
  assert.deepEqual(seen.at(-1), ["speed", null]);
  await user.type(speed, "2.25{Enter}");
  assert.deepEqual(seen.at(-1), ["speed", 2.25]);

  // Select shows placeholder when unset, cancels on Escape, and commits selected option.
  const voice = screen.getByRole("combobox", { name: "Voice" });
  assert.ok(voice.textContent?.includes(locale.playground.inputs.select));
  voice.focus();
  await user.keyboard("{Enter}");
  await screen.findByRole("option", { name: "bob" });
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("listbox"), null));
  assert.equal(voice.getAttribute("aria-expanded"), "false");
  assert.equal(seen.some(([name]) => name === "voice"), false);

  await user.click(voice);
  await user.click(await screen.findByRole("option", { name: "bob" }));
  await waitFor(() => assert.deepEqual(seen.at(-1), ["voice", "bob"]));

  // Select without options falls back to text input with discoveryPending placeholder.
  const pending = screen.getByRole("textbox", { name: "Pending voice" }) as HTMLInputElement;
  assert.equal(pending.placeholder, locale.playground.inputs.discoveryPending);
  await user.type(pending, "custom");
  assert.deepEqual(seen.at(-1), ["pending_voice", "custom"]);

  // JSON field stringifies object values and propagates raw edits.
  const extra = screen.getByRole("textbox", { name: "Extra JSON" }) as HTMLTextAreaElement;
  assert.equal(extra.value, '{"ok":true}');
  assert.equal(extra.placeholder, "{}");
  fireEvent.change(extra, { target: { value: '{"ok":false}' } });
  assert.deepEqual(seen.at(-1), ["extra", '{"ok":false}']);

  // File inputs keep accept filters and read selected files as data URLs.
  const cover = screen.getByLabelText("Cover image") as HTMLInputElement;
  const attachment = screen.getByLabelText("Attachment") as HTMLInputElement;
  assert.equal(cover.accept, "image/*");
  assert.equal(attachment.getAttribute("accept"), null);
  const originalFileReader = globalThis.FileReader;
  Object.defineProperty(globalThis, "FileReader", { configurable: true, value: dom.window.FileReader });
  try {
    await user.upload(cover, new dom.window.File(["PNG"], "cover.png", { type: "image/png" }));
    await waitFor(() => assert.match(String(seen.find(([name]) => name === "cover")?.[1] ?? ""), /^data:image\/png;base64,/));
  } finally {
    Object.defineProperty(globalThis, "FileReader", { configurable: true, value: originalFileReader });
  }
});
