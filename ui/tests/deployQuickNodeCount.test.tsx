// Run from ui/: node_modules/.bin/tsx --import ./tests/helpers/rtlTimeout.ts --import ./tests/helpers/reactDomOrder.ts --test tests/deployQuickNodeCount.test.tsx
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { fixturePdModes } from "./helpers/engineFixture.ts";

const { i18n, locale } = await createI18n(["deploy", "images", "nodes"]);
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
import type { DeployFormInstance } from "../src/ui-kit/form/DeployForm.tsx";
const { useDeployForm, DeployForm: DeploymentForm } = await import("../src/ui-kit/form/DeployForm.tsx");
const DeployQuickForm = (await import("../src/pages/deploy/DeployQuickForm.tsx")).default;
const DeployResourceStep = (await import("../src/pages/deploy/DeployResourceStep.tsx")).default;
const { buildPayload } = await import("../src/pages/deploy/deployHelpers.ts");
afterEach(cleanup);
after(() => dom.window.close());

// No dictionary fields are needed at this node-count ownership seam. The
// real QuickForm, NodeSection, DeployFields and InputNumbers create every
// node-count control; the host copies no control markup or topology logic.
// Management APIs and fetch are not mocked.
const profile = {
  name: "vllm", sleep: { supported: false }, quick_form_keys: [], param_specs: [],
  pd_modes: fixturePdModes("vllm"),
} as React.ComponentProps<typeof DeployQuickForm>["profile"];
const model = { id: 1, name: "model", input_modalities: ["text"] } as never;
const w = locale.deploy.workbench;

function renderQuick(mode: "auto" | "multi" = "auto", vram?: number) {
  let current: DeployFormInstance;
  function Host() {
    const form = useDeployForm({
        engine: "vllm", image_mode: "auto", command_mode: "engine",
        target_vendor: "nvidia", node_selection_mode: mode,
        nnodes: mode === "multi" ? 2 : 1, replicas: 1, vram_limit_gib: vram,
      });
    current = form;
    return (
      <DeploymentForm form={form}>
        <DeployQuickForm templates={[]} knownNodes={new Map()} selectedModel={model}
          profile={profile} engine="vllm" images={[]} result={null} loading={false} />
      </DeploymentForm>
    );
  }
  const view = render(<I18nextProvider i18n={i18n}><Host /></I18nextProvider>);
  return { ...view, form: current!, payload: () => buildPayload(current!.getFieldsValue(true)).payload };
}

function visibleNodeCounts() {
  return screen.queryAllByRole("spinbutton").filter((control) => control.id === "nnodes") as HTMLInputElement[];
}

function topologyCard(title: string) {
  const card = screen.getByText(title, { exact: true }).closest("button");
  assert.ok(card, `topology caption ${title} belongs to a real button`);
  return card;
}

test("multi-node QuickForm exposes one uniquely labelled, bounded node-count input", () => {
  const { container, payload } = renderQuick("multi");
  const controls = visibleNodeCounts();
  const actual = controls.map((control) => ({
    id: control.id, value: control.value,
    min: control.getAttribute("min"), max: control.getAttribute("max"),
    step: control.getAttribute("step"), label: control.getAttribute("aria-label"),
    inNodeCardHeader: control.closest(".deploy-node-card-head") !== null,
  }));
  assert.equal(controls.length, 1, `expected one visible node-count input; actual=${JSON.stringify(actual)}`);
  const [control] = controls;
  assert.equal(container.querySelectorAll('[id="nnodes"]').length, 1, "node-count DOM id is unique");
  assert.equal(screen.getByLabelText(w.node.nodeCount), control, "visible Nodes caption names the one input");
  assert.equal(control.value, "2");
  assert.equal(control.getAttribute("min"), "2");
  assert.equal(control.getAttribute("max"), "16");
  fireEvent.focus(control);
  assert.equal(control.getAttribute("step"), "1");
  assert.equal(payload().nnodes, 2);
});

test("real single-to-multi edits and return preserve numeric nnodes in buildPayload", async () => {
  const { form, payload } = renderQuick();
  const user = userEvent.setup({ document: dom.window.document });
  assert.equal(visibleNodeCounts().length, 0);
  assert.equal(form.getFieldValue("nnodes"), 1);
  assert.equal(payload().nnodes, 1);
  await user.click(topologyCard(w.node.multi));
  const bounded = visibleNodeCounts().filter((control) => control.getAttribute("min") === "2");
  assert.equal(bounded.length, 1, "the real node card owns its bounded input");
  await user.click(bounded[0]);
  await user.keyboard("{ArrowUp}");
  await waitFor(() => assert.equal(payload().nnodes, 3));
  assert.equal(form.getFieldValue("nnodes"), 3);
  assert.equal(typeof payload().nnodes, "number");
  await user.click(topologyCard(w.node.single));
  assert.equal(visibleNodeCounts().length, 0);
  assert.equal(form.getFieldValue("nnodes"), 1);
  assert.equal(payload().nnodes, 1);
  assert.equal(payload().replicas, 1);
});

test("real PD topology keeps ordinary nnodes one and projects its separate role counts", async () => {
  const { form, payload } = renderQuick();
  const user = userEvent.setup({ document: dom.window.document });
  await user.click(topologyCard(w.node.pd));
  await waitFor(() => assert.equal(form.getFieldValue("pd_mode"), "vllm-nixl-ucx"));
  assert.equal(visibleNodeCounts().length, 0);
  assert.equal(form.getFieldValue("nnodes"), 1);
  assert.equal(payload().nnodes, 1);
  assert.equal(payload().replicas, 1);
  assert.deepEqual(payload().placement, { pd: {
    mode: "vllm-nixl-ucx", fallback: "decode", kv_load_failure: "fail",
    roles: { decode: { tp: 1, units: [{}] }, prefill: { tp: 1, units: [{}] } },
  } });
  for (const role of ["decode", "prefill"]) {
    const name = locale.deploy.pd.tpAria.replace("{{role}}", locale.deploy.pd.role[role]);
    assert.equal((screen.getByRole("spinbutton", { name }) as HTMLInputElement).value, "1");
  }
});

test("multi-node edits stay within 2–16 nodes in the draft and payload", () => {
  const { payload } = renderQuick("multi");
  const [input] = visibleNodeCounts();
  fireEvent.change(input, { target: { value: "1" } });
  assert.equal(payload().nnodes, 2);
  fireEvent.blur(input);
  assert.equal(input.value, "2");
  assert.equal(payload().nnodes, 2);
  fireEvent.change(input, { target: { value: "17" } });
  fireEvent.keyDown(input, { key: "Enter" });
  assert.equal(input.value, "16");
  assert.equal(payload().nnodes, 16);
});

test("typing zero keeps the VRAM limit editable and blur submits one GiB", () => {
  const { container, payload } = renderQuick("auto", 16);
  const input = container.querySelector<HTMLInputElement>("#vram_limit_gib")!;
  fireEvent.change(input, { target: { value: "0" } });
  assert.equal(input.isConnected, true);
  assert.equal(input.value, "0");
  assert.equal(payload().vram_limit_gib, 16);
  fireEvent.blur(input);
  assert.equal(input.value, "1");
  assert.equal(payload().vram_limit_gib, 1);
});

for (const mode of ["quick", "expert"]) {
  test(`${mode} single-node replicas settle to 32 without reporting 33`, () => {
    let form!: DeployFormInstance;
    function Host() {
      form = useDeployForm({ engine: "vllm", node_selection_mode: "auto", nnodes: 1, replicas: 1 });
      return <DeploymentForm form={form}><DeployResourceStep profile={profile} result={null} /></DeploymentForm>;
    }
    if (mode === "quick") form = renderQuick().form;
    else render(<I18nextProvider i18n={i18n}><Host /></I18nextProvider>);
    const input = screen.getByRole("spinbutton", { name: locale.deploy.catalog.replicas }) as HTMLInputElement;
    const replicas = () => buildPayload(form.getFieldsValue(true)).payload.replicas;
    fireEvent.change(input, { target: { value: "33" } });
    assert.equal(replicas(), 1);
    fireEvent.blur(input);
    assert.equal(input.value, "32");
    assert.equal(replicas(), 32);
    fireEvent.change(input, { target: { value: "0" } });
    fireEvent.keyDown(input, { key: "Enter" });
    assert.equal(replicas(), 1);
  });
}
