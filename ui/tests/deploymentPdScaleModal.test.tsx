import { createI18n, dom } from "./helpers/dom.ts";
import { installFleet } from "./helpers/fakeFleet.ts";
import { fixturePdModes } from "./helpers/engineFixture.ts";
import assert from "node:assert/strict";
import { test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import type { Deployment } from "../src/api.ts";

for (const name of ["KeyboardEvent", "Document", "AbortController", "AbortSignal"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { default: Modal } = await import("../src/pages/DeploymentPdScaleModal.tsx");
const { api } = await import("../src/api.ts");
const { i18n, locale } = await createI18n(["deploy", "deployments", "common"]);

test("PD scaling preserves unsaved units across polling, locks a pending save and resets on reopen", async t => {
  const original = { ...api };
  t.after(() => { cleanup(); Object.assign(api, original); });
  installFleet(api, []);
  const modes = fixturePdModes("vllm");
  t.mock.method(api, "engines", async () => ({ items: [{ name: "vllm", pd_modes: modes }] }));
  const calls: unknown[] = [];
  let fail!: (error: Error) => void;
  t.mock.method(api, "updateDeploymentPd", (id, body) => {
    calls.push({ id, body });
    return new Promise((_, reject) => { fail = reject; });
  });
  let closed = 0;
  const view = (open: boolean) => (
    <I18nextProvider i18n={i18n}>
      <Modal open={open} dep={{
        id: 17, engine: "vllm", placement_mode: "auto",
        pd: { mode: "vllm-nixl-ucx", fallback: "decode", roles: [
          { role: "decode", units: [{}] }, { role: "prefill", units: [{}] },
        ] },
      } as Deployment} onClose={() => closed++} onChanged={() => assert.fail("save failed")} />
    </I18nextProvider>
  );
  const user = userEvent.setup();
  const { rerender } = render(view(true));
  const scale = locale.deployments.detail.pd.scale;
  const button = (name: string) => screen.getByRole("button", { name });
  const units = () => document.querySelectorAll(".deploy-pd-unit-row").length;
  await user.click(button(i18n.t("deployments:detail.pd.scale.addUnit", { role: locale.deploy.pd.role.decode })));
  rerender(view(true));
  assert.equal(units(), 3);
  await user.click(button(scale.save));
  await waitFor(() => assert.equal(calls.length, 1));
  await user.keyboard("{Escape}");
  await user.click(button(scale.cancel));
  await user.click(button(scale.save));
  assert.equal(closed, 0);
  assert.deepEqual(calls, [{ id: 17, body: {
    roles: { decode: { units: [{}, {}] } },
  } }]);
  fail(new Error("cannot resize"));
  await screen.findByText(/cannot resize/);
  assert.equal(units(), 3);
  await user.click(button(scale.cancel));
  assert.equal(closed, 1);
  rerender(view(false));
  rerender(view(true));
  assert.equal(units(), 2);
  assert.equal(Boolean(screen.queryByText(/cannot resize/)), false);
});

for (const conflict of [false, true]) {
  test(conflict ? "competing edits to decode require review before saving" : "fallback alone never resubmits units after a concurrent scale", async t => {
    const original = { ...api };
    t.after(() => { cleanup(); Object.assign(api, original); });
    installFleet(api, []);
    t.mock.method(api, "engines", async () => ({ items: [{ name: "vllm", pd_modes: fixturePdModes("vllm") }] }));
    const calls: unknown[] = [];
    t.mock.method(api, "updateDeploymentPd", async (_, body) => { calls.push(body); });
    const view = (count: number) => (
      <I18nextProvider i18n={i18n}>
        <Modal open dep={{
          id: 17, engine: "vllm", placement_mode: "auto",
          pd: { mode: "vllm-nixl-ucx", fallback: "decode", roles: [
            { role: "decode", units: Array.from({ length: count }, () => ({})) },
            { role: "prefill", units: [{}] },
          ] },
        } as Deployment} onClose={() => {}} onChanged={() => {}} />
      </I18nextProvider>
    );
    const user = userEvent.setup();
    const { rerender } = render(view(1));
    const scale = locale.deployments.detail.pd.scale;
    if (conflict) {
      await user.click(screen.getByRole("button", { name: i18n.t("deployments:detail.pd.scale.addUnit", { role: locale.deploy.pd.role.decode }) }));
    }
    rerender(view(3));
    await user.click(screen.getByRole("combobox", { name: scale.fallback }));
    await user.click(await screen.findByRole("option", { name: locale.deploy.pd.fallbackOption.fail }));
    await user.click(screen.getByRole("button", { name: scale.save }));
    if (conflict) {
      assert.deepEqual(calls, []);
      await screen.findByText(/Refresh and try again/);
    } else {
      await waitFor(() => assert.deepEqual(calls, [{ fallback: "fail" }]));
    }
  });
}

test("competing edits to fallback require review before saving", async t => {
  const original = { ...api };
  t.after(() => { cleanup(); Object.assign(api, original); });
  installFleet(api, []);
  t.mock.method(api, "engines", async () => ({ items: [{ name: "vllm", pd_modes: fixturePdModes("vllm") }] }));
  const calls: unknown[] = [];
  t.mock.method(api, "updateDeploymentPd", async (_, body) => { calls.push(body); });
  const view = (fallback: string) => (
    <I18nextProvider i18n={i18n}>
      <Modal open dep={{
        id: 17, engine: "vllm", placement_mode: "auto",
        pd: { mode: "vllm-nixl-ucx", fallback, roles: [
          { role: "decode", units: [{}] },
          { role: "prefill", units: [{}] },
        ] },
      } as Deployment} onClose={() => {}} onChanged={() => {}} />
    </I18nextProvider>
  );
  const user = userEvent.setup();
  const { rerender } = render(view("decode"));
  const scale = locale.deployments.detail.pd.scale;
  await user.click(screen.getByRole("combobox", { name: scale.fallback }));
  await user.click(await screen.findByRole("option", { name: locale.deploy.pd.fallbackOption.fail }));
  rerender(view("prefill"));
  await user.click(screen.getByRole("button", { name: scale.save }));
  assert.deepEqual(calls, []);
  await screen.findByText(/Refresh and try again/);
});
