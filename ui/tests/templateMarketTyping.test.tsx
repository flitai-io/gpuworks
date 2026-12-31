import { createI18n } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";

const { MemoryRouter, useNavigate } = await import("react-router-dom");
const { act, cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const { default: TemplateMarket } = await import("../src/pages/inferenceTemplates/TemplateMarket.tsx");
const { i18n } = await createI18n(["inferenceTemplates"]);
afterEach(cleanup);

test("letters typed while the address takes over the search are kept and searched", async t => {
  t.mock.method(api, "detectedInferenceTemplateChips", async () => ({ items: [] }));
  t.mock.method(api, "inferenceTemplateChips", async () => ({ items: [] }));
  const plans = t.mock.method(api.community, "plans", async () => ({
    page: 1, total: 0, items: [], engines: [], index_revision: 9, next_cursor: null, last_cursor: null, last_verified_at: null, expired: false,
  }));
  // The search waits 300 ms after a letter; run that timer by hand.
  const due: (() => void)[] = [];
  const setTimer = window.setTimeout;
  t.mock.method(window, "setTimeout", ((run: () => void, ms?: number, ...rest: unknown[]) =>
    ms === 300 ? due.push(run) : setTimer(run, ms, ...rest)) as typeof window.setTimeout);
  let go!: ReturnType<typeof useNavigate>;
  const Back = () => { go = useNavigate(); return null; };
  render(<I18nextProvider i18n={i18n}>
    <MemoryRouter initialEntries={["/inference-templates?view=market&q=old", "/inference-templates?view=market"]}>
      <Back /><TemplateMarket compact={false} addingChip={false} setAddingChip={() => {}} />
    </MemoryRouter>
  </I18nextProvider>);
  const box = await screen.findByRole("textbox") as HTMLInputElement;
  const asked = () => plans.mock.calls.at(-1)?.arguments[0].q;

  fireEvent.change(box, { target: { value: "q" } });
  act(() => {
    due.pop()!(); // asks for "q"; the address changes when this act ends
    fireEvent.change(box, { target: { value: "qw" } });
  });
  assert.equal(box.value, "qw");
  act(() => due.pop()!());
  await waitFor(() => assert.equal(asked(), "qw"));
  assert.equal(box.value, "qw");

  // A search that comes from elsewhere still replaces what is in the box.
  act(() => { go(-1); });
  await waitFor(() => assert.equal(box.value, "old"));
  await waitFor(() => assert.equal(asked(), "old"));
});
