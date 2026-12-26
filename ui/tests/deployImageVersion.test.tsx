import { createI18n, dom } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";

for (const name of ["KeyboardEvent", "Document", "AbortController", "AbortSignal"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
const { cleanup, fireEvent, render, screen } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { DeployForm } = await import("../src/ui-kit/form/DeployForm.tsx");
const { createDeployForm } = await import("../src/ui-kit/form/deployFormStore.ts");
const { default: DeployImageFields } = await import("../src/pages/deploy/DeployImageFields.tsx");
const { i18n, locale } = await createI18n(["deploy", "common"]);
afterEach(cleanup);

function renderVersions() {
  const form = createDeployForm({ image_mode: "catalog", image_series_id: 10, image_version_id: 1 });
  const versions = ["1.0", "2.0"].map((engine_version, i) => ({
    engine_version, id: i + 1, series_id: 10, framework: "cuda", framework_version: "13", arch: "amd64",
  }));
  let submits = 0;
  const view = (series?: number) => (
    <I18nextProvider i18n={i18n}>
      <form onSubmit={e => { e.preventDefault(); submits++; }}>
        <DeployForm form={form}>
          <DeployImageFields engines={{ loading: false, data: [] }} imageMode="catalog"
            inferenceSeries={[{ id: 10, name: "CUDA" }] as never} imageSeriesLoading={false}
            selectedSeriesID={series} catalogVersions={versions as never} autoResolutionText="" compatibilityWarnings={[]} />
        </DeployForm>
        <button type="submit">Submit</button>
      </form>
    </I18nextProvider>
  );
  const { rerender } = render(view(10));
  const user = userEvent.setup();
  const box = screen.getByRole("combobox", { name: locale.deploy.image.version }) as HTMLInputElement;
  return { form, view, rerender, user, box, submissions: () => submits };
}

for (const action of ["Enter", "Tab"]) {
  test(`${action} replaces a selected image version with the first search match`, async () => {
    const { form, user, box, submissions } = renderVersions();
    await user.type(box, "2.0");
    await screen.findByRole("option", { name: /v2\.0/ });
    await user.keyboard(`{${action}}`);
    assert.equal(form.getFieldValue("image_version_id"), 2);
    assert.equal(submissions(), 0);
  });
}

test("image version search starts fresh, preserves the choice on Escape and lock, and never submits an unmatched query", async () => {
  const { form, view, rerender, user, box, submissions } = renderVersions();
  box.focus();
  await user.keyboard("{ArrowDown}absent");
  assert.equal(box.value, "absent");
  await user.keyboard("{Enter}");
  assert.equal(submissions(), 0);
  await user.keyboard("{Escape}");
  assert.equal(form.getFieldValue("image_version_id"), 1);
  await user.type(box, "2.0");
  await screen.findByRole("option", { name: /v2\.0/ });
  fireEvent.keyDown(box, { key: "Enter", isComposing: true });
  assert.equal(form.getFieldValue("image_version_id"), 1);
  rerender(view());
  assert.equal(box.getAttribute("aria-expanded"), "false");
  rerender(view(10));
  await user.type(box, "2.0");
  assert.equal(box.value, "2.0");
  await user.keyboard("{ArrowDown}{Enter}");
  assert.equal(form.getFieldValue("image_version_id"), 2);
  assert.equal(submissions(), 0);
});
