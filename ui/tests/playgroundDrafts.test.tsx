import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import type { PlaygroundOperation } from "../src/pages/playground/types.ts";

const { i18n, locale } = await createI18n(["playground"]);
const { MemoryRouter, useLocation } = await import("react-router-dom");
const { act, cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: RequestDrawer } = await import("../src/pages/playground/RequestDrawer.tsx");
const { default: CompletionPage } = await import("../src/pages/playground/CompletionPage.tsx");
const { default: AudioPage } = await import("../src/pages/playground/AudioPage.tsx");
const { default: VideoPage } = await import("../src/pages/playground/VideoPage.tsx");
const { default: InputsForm } = await import("../src/pages/playground/InputsForm.tsx");
const originalFetch = globalThis.fetch;
afterEach(() => { cleanup(); globalThis.fetch = originalFetch; });

const completion: PlaygroundOperation = {
  type: "openai.completions", endpoint: "/v1/completions", renderer: "completion", mode: "stream",
  response: "sse", request_encodings: ["json"], example_input: { prompt: "Example" },
  discovery: [{ name: "openapi", endpoint: "/openapi.json" }],
};
const audio: PlaygroundOperation = {
  type: "openai.audio.transcribe", endpoint: "/v1/audio/transcriptions", renderer: "audio",
  response: "json", mode: "sync", request_encodings: ["multipart"],
};
const catalog = (operation: PlaygroundOperation, ids: string[]) => ({
  models: ids.map((id) => ({ id, label: id, capability: "chat" as const, sleeping: false, public_data_plane: true, operations: [operation] })),
  parameters: [], html_preview: { allow_network: false },
});
function Location() {
  return <output data-testid="model">{new URLSearchParams(useLocation().search).get("model")}</output>;
}
function page(view: React.ReactNode) {
  return <I18nextProvider i18n={i18n}><MemoryRouter><Location />{view}</MemoryRouter></I18nextProvider>;
}
for (const [Page, op] of [[CompletionPage, completion], [AudioPage, audio]] as const) {
  test(op.type + " preserves the explicit selection when an open catalog removes it", async () => {
    const user = userEvent.setup();
    const view = (ids: string[]) => page(<Page catalog={catalog(op, ids)} />);
    const both = ["alpha", "beta"];
    const { rerender } = render(view(both));
    await user.click(screen.getByRole("combobox"));
    await user.click(await screen.findByRole("option", { name: "beta" }));
    await waitFor(() => assert.equal(screen.getByTestId("model").textContent, "beta"));
    if (op === completion) fireEvent.change(screen.getByRole("textbox"), { target: { value: "draft" } });
    await user.click(screen.getByRole("combobox"));
    await screen.findByRole("option", { name: "beta" });
    rerender(view(["alpha"]));
    assert.ok(screen.getByText(locale.playground.page.unavailableModel.replace("{{model}}", "beta")));
    assert.equal(screen.getByTestId("model").textContent, "beta");
    rerender(view(both));
    if (op === completion) assert.ok(screen.getByDisplayValue("draft"));
  });
}

test("completion typeahead leaves the draft and fractional token count intact", async () => {
  const user = userEvent.setup();
  render(page(<CompletionPage catalog={catalog(completion, ["alpha", "beta"])} />));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "edited" } });
  const trigger = screen.getByRole("combobox");
  trigger.focus();
  await user.keyboard("b");
  assert.equal(trigger.textContent, "alpha");
  assert.equal(trigger.getAttribute("aria-expanded"), "true");
  await waitFor(() => assert.ok(document.activeElement !== trigger, "the list has the focus"));
  await user.keyboard("{Escape}");
  await waitFor(() => assert.ok(document.activeElement === trigger, "focus is back on the button"));
  assert.ok(screen.getByDisplayValue("edited"));
  const tokens = screen.getByRole("spinbutton");
  await user.clear(tokens);
  await user.type(tokens, "1.5");
  await user.tab();
  await user.click(screen.getByRole("button", { name: "Request JSON" }));
  assert.equal(JSON.parse((screen.getByRole("textbox", { name: "Raw request body" }) as HTMLTextAreaElement).value).max_tokens, 1.5);
});

for (const action of ["edit", "switch", "reopen"]) {
  test("late OpenAPI response cannot replace a draft after " + action, async () => {
    let finish!: (value: Response) => void;
    globalThis.fetch = () => new Promise((resolve) => { finish = resolve; });
    const user = userEvent.setup();
    const view = (model: string) => page(<RequestDrawer model={model} operation={completion} body={{ model }} onSend={() => undefined} />);
    const { rerender } = render(view("alpha"));
    const open = () => user.click(screen.getByRole("button", { name: "Request JSON" }));
    await open();
    await user.click(screen.getByRole("button", { name: "OpenAPI skeleton" }));
    const raw = () => screen.getByRole("textbox", { name: "Raw request body" }) as HTMLTextAreaElement;
    if (action === "edit") fireEvent.change(raw(), { target: { value: '{"prompt":"edited"}' } });
    if (action === "switch") rerender(view("beta"));
    if (action === "reopen") {
      await user.keyboard("{Escape}");
      await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true));
      await open();
    }
    const before = raw().value;
    await act(async () => finish(Response.json({ paths: { "/v1/completions": { post: {
      requestBody: { content: { "application/json": { schema: { required: ["late"] } } } },
    } } } })));
    assert.equal(raw().value, before);
  });
}

test("a select displays the first declared default without rewriting the array", async () => {
  const changes: unknown[] = [];
  render(page(<InputsForm fields={[
    { name: "sizes", kind: "select", multiple: true, options: ["small", "large"], default: ["large", "small"] },
    { name: "seed", kind: "number" },
  ]} values={{ sizes: ["large", "small"], seed: 7 }} onChange={(_, value) => changes.push(value)} />));
  assert.equal(screen.getByRole("combobox").textContent, "large");
  assert.deepEqual(changes, []);
});

test("a declared number retains the prior value on incomplete input", () => {
  const changes: unknown[] = [];
  render(page(<InputsForm fields={[{ name: "seed", kind: "number" }]} values={{ seed: 7 }} onChange={(_, value) => changes.push(value)} />));
  incomplete(screen.getByRole("spinbutton") as HTMLInputElement);
  assert.equal((screen.getByRole("spinbutton") as HTMLInputElement).value, "7");
  assert.deepEqual(changes, []);
});

// Browsers expose a lone minus as an empty number with badInput, unlike a real clear.
function incomplete(field: HTMLInputElement) {
  field.focus();
  Object.defineProperty(field, "validity", { configurable: true, value: { badInput: true } });
  fireEvent.input(field, { target: { value: "" }, data: "-" });
  Reflect.deleteProperty(field, "validity");
  fireEvent.blur(field);
}

test("an unfinished duration keeps the previously entered seconds and the job shows numeric progress", async () => {
  const video: PlaygroundOperation = { type: "openai.video.generate", endpoint: "/v1/videos", renderer: "video", response: "video", mode: "async", request_encodings: ["json"],
    async: {
      id_field: "id", status_field: "status", success_statuses: ["completed"], failure_statuses: ["failed"],
      poll_method: "GET", poll_endpoint: "{endpoint}/{id}", content_method: "GET", content_endpoint: "{endpoint}/{id}/content",
      cancel_method: "DELETE", cancel_endpoint: "{endpoint}/{id}",
    },
  };
  let seconds: number | undefined;
  globalThis.fetch = async (input, init) => {
    if (String(input).endsWith("/v1/videos") && init?.method === "POST") {
      seconds = JSON.parse(String(init.body)).seconds;
      return Response.json({ id: "vid-1", status: "queued" }, { status: 202 });
    }
    assert.match(String(input), /videos\/vid-1/);
    return Response.json({ id: "vid-1", status: "running", progress: 45 });
  };
  render(page(<VideoPage catalog={catalog(video, ["video"])} />));
  const field = screen.getByRole("spinbutton") as HTMLInputElement;
  fireEvent.change(field, { target: { value: "12" } });
  incomplete(field);
  assert.equal(field.value, "12");
  await userEvent.setup().click(screen.getByRole("button", { name: "Generate Video" }));
  await screen.findByText("running");
  assert.ok(screen.getByText("45%"));
  assert.equal(seconds, 12);
  assert.equal(screen.getByRole("progressbar").getAttribute("aria-valuenow"), "45");
});

test("RequestDrawer sends late images with the edited question", async () => {
  let sent = "";
  const view = (images?: string[]) => page(<RequestDrawer model="vision" operation={{ ...completion, renderer: "decision" }}
    body={{ model: "vision", questions: [{ question: "original" }], images }} onSend={(raw) => { sent = raw; }} />);
  const { rerender } = render(view());
  fireEvent.click(screen.getByRole("button", { name: "Request JSON" }));
  const field = await screen.findByRole("textbox", { name: "Raw request body" });
  const edited = { model: "vision", questions: [{ question: "edited" }], custom: 42 };
  fireEvent.change(field, { target: { value: JSON.stringify(edited) } });
  const images = ["data:image/png;base64,YQ==", "data:image/png;base64,Yg=="];
  rerender(view(images.slice(0, 1)));
  rerender(view(images));
  fireEvent.click(screen.getByRole("button", { name: locale.playground.requestDrawer.send }));
  assert.deepEqual(JSON.parse(sent), { ...edited, images });
});
