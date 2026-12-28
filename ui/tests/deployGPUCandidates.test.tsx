import { createDeployForm } from "../src/ui-kit/form/deployFormStore.ts";
import { dom, createI18n } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import type { GPU, GPUCandidates, Node as GPUNode, EvaluateResponse } from "../src/api.ts";

const { render, screen, cleanup, waitFor, fireEvent } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { useDeployForm, DeployForm: DeploymentForm } = await import("../src/ui-kit/form/DeployForm.tsx");
const { GPUGrid } = await import("../src/pages/deploy/DeployChoiceCards.tsx");
const { gpuSelectOptions, nativeSliceLabel } = await import("../src/pages/deploy/gpuOptions.ts");
const { gpuResourceHint } = await import("../src/pages/deploy/gpuResourceHint.ts");
const ResourceStep = (await import("../src/pages/deploy/DeployResourceStep.tsx")).default;
const { api } = await import("../src/api.ts");
const { installFleet } = await import("./helpers/fakeFleet.ts");
const { i18n } = await createI18n(["deploy", "nodes"]);
const t = i18n.getFixedT("en", "deploy");
const tc = i18n.getFixedT("en", "common");
const originalAPI = { ...api };
afterEach(() => { cleanup(); Object.assign(api, originalAPI); });
after(() => dom.window.close());

const gpus = [0, 1].map((index) => ({ index, uuid: `gpu-${index}`, name: "Test GPU", memory_total_bytes: 64 * 1024 ** 3, schedulable: true, health_status: "OK" })) as GPU[];
const node = { uuid: "node-a", name: "node-a", state: "online", gpu_count: 2, gpus } as GPUNode;
const candidates = (available: boolean, uuid = node.uuid): GPUCandidates => ({ node_uuid: uuid, items: [
  { index: 0, available, ...(!available ? { reason: { code: "no_free_gpu" } } : {}) },
  { index: 1, available: true },
] });
let form: ReturnType<typeof useDeployForm>;
function Grid({ value, pending = false, uuid = node.uuid, selected = [], cards = gpus, automatic }: { value?: GPUCandidates; pending?: boolean; uuid?: string; selected?: number[]; cards?: GPU[]; automatic?: number[] }) {
  form = useDeployForm({ node_selection_mode: "manual", gpu_indexes: selected });
  return <I18nextProvider i18n={i18n}><DeploymentForm form={form}>
    <GPUGrid node={{ ...node, uuid, gpus: cards }} automatic={automatic} resourceContext={{ nodeUUID: uuid, candidates: value, pending, t }} />
  </DeploymentForm></I18nextProvider>;
}

test("resource-unavailable cards show a reason but remain selectable by keyboard", async () => {
  render(<Grid value={candidates(false)} />);
  const busy = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
  assert.equal(busy.disabled, false);
  assert.ok(busy.classList.contains("is-degraded"));
  assert.match(busy.title, /Resources unavailable: This GPU has no free resources/);
  assert.ok(!(screen.getByRole("button", { name: "1" }) as HTMLButtonElement).classList.contains("is-degraded"));
  busy.focus();
  await userEvent.setup({ document: dom.window.document }).keyboard(" ");
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [0]);
});

test("whole-GPU allocation has a specific bilingual reason without mislabeling shared memory", async () => {
  for (const [lng, wholeText, memoryText] of [
    ["zh", "该 GPU 已被推理服务整卡占用", "可用显存 8.0 GiB，不足所需 16.5 GiB"],
    ["en", "This GPU is fully allocated to an inference service", "Available memory 8.0 GiB is below the required 16.5 GiB"],
  ] as const) {
    const { i18n: localized } = await createI18n(["deploy"], lng);
    const translate = localized.getFixedT(lng, "deploy");
    for (const [code, expected] of [["gpu_whole_allocated", wholeText], ["no_fit", memoryText], ["no_free_gpu", ""]]) {
      const value: GPUCandidates = { node_uuid: node.uuid, items: [{ index: 0, available: false, reason: { code, params: { available_gib: "8.0", required_gib: "16.5" } } }] };
      const context = { nodeUUID: node.uuid, candidates: value, t: translate };
      const hint = gpuResourceHint(gpus[0], context);
      assert.equal(hint?.unavailable, true);
      if (expected) assert.ok(hint?.text.includes(expected), hint?.text);
      if (code !== "gpu_whole_allocated") assert.ok(!hint?.text.includes(wholeText), hint?.text);
      const option = gpuSelectOptions(gpus, localized.getFixedT(lng, "common"), context)[0];
      assert.equal(option.disabled, false);
      if (expected) assert.ok(option.label.includes(expected), option.label);
    }
  }
});

test("a whole-GPU allocation warning stays selectable and removable", async () => {
  const value: GPUCandidates = { node_uuid: node.uuid, items: [{ index: 0, available: false, reason: { code: "gpu_whole_allocated" } }] };
  render(<Grid value={value} />);
  const card = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
  assert.equal(card.disabled, false);
  assert.match(card.title, /This GPU is fully allocated to an inference service/);
  assert.ok(card.classList.contains("is-degraded"));
  const user = userEvent.setup({ document: dom.window.document });
  await user.click(card);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [0]);
  await user.click(card);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), []);
});

// A busy card stays selectable (the deployment waits for it); a card that
// takes no work is selectable only when the server evaluated it as hosting
// this request - a partition beside a process outside the platform.
test("inventory schedulability or the server's verdict for this request gates selection", () => {
  const view = render(<Grid value={candidates(true)} />);
  for (const schedulable of [false, true]) {
    for (const available of [false, true]) {
      view.rerender(<Grid value={candidates(available)} cards={gpus.map((gpu) => ({ ...gpu, schedulable }))} />);
      const button = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
      assert.equal(button.disabled, !schedulable && !available);
      assert.equal(button.classList.contains("is-degraded"), schedulable && !available);
    }
  }
});

test("a shareable dGPU result clears the resource warning without changing selection", async () => {
  const view = render(<Grid value={candidates(false)} />);
  await userEvent.setup({ document: dom.window.document }).click(screen.getByRole("button", { name: "0" }));
  view.rerender(<Grid value={candidates(true)} />);
  const card = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
  assert.equal(card.disabled, false);
  assert.ok(!card.classList.contains("is-degraded"));
  assert.doesNotMatch(card.title, /Resources unavailable/);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [0]);
});

test("a selected card that loses resources stays removable and may be selected again", async () => {
  const view = render(<Grid value={candidates(true)} selected={[0]} />);
  view.rerender(<Grid value={candidates(false)} />);
  const user = userEvent.setup({ document: dom.window.document });
  await user.click(screen.getByRole("button", { name: "0" }));
  assert.deepEqual(form.getFieldValue("gpu_indexes"), []);
  await user.click(screen.getByRole("button", { name: "0" }));
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [0]);
});

test("a selected card that becomes unschedulable can be removed but not selected again", async () => {
  render(<Grid value={candidates(false)} selected={[0]} cards={gpus.map((gpu) => ({ ...gpu, schedulable: false }))} />);
  const button = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
  assert.equal(button.disabled, false);
  await userEvent.setup({ document: dom.window.document }).click(button);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), []);
  await waitFor(() => assert.equal(button.disabled, true));
});

test("pending, missing, partial and old-node feedback means unknown without disabling cards", () => {
  const view = render(<Grid value={candidates(false)} pending />);
  const assertUnknown = () => {
    const button = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
    assert.equal(button.disabled, false);
    assert.match(button.title, /Resource availability has not been evaluated/);
    assert.doesNotMatch(button.title, /Resources unavailable/);
  };
  assertUnknown();
  view.rerender(<Grid value={candidates(false)} uuid="node-b" />); assertUnknown();
  view.rerender(<Grid />); assertUnknown();
  view.rerender(<Grid value={{ node_uuid: node.uuid, items: [] }} />); assertUnknown();
});

test("dropdown availability is informational and missing device indexes remain disabled", () => {
  for (const schedulable of [false, true]) {
    for (const available of [false, true]) {
      const cards = gpus.map((gpu) => ({ ...gpu, schedulable }));
      const result = gpuSelectOptions(cards, tc, { nodeUUID: node.uuid, candidates: candidates(available), t });
      assert.equal(result[0].disabled, !schedulable && !available);
      assert.equal(result[0].value, 0);
      if (schedulable && !available) assert.match(result[0].label, /This GPU has no free resources/);
    }
  }
  const unnumbered = [{ ...gpus[0], index: -1 }];
  assert.equal(gpuSelectOptions(unnumbered, tc, { nodeUUID: node.uuid, candidates: candidates(true), t })[0].disabled, true);
  assert.equal(gpuSelectOptions([{ ...gpus[0], schedulable: false }], tc, { nodeUUID: node.uuid, selected: [0], t })[0].disabled, false);
});

test("expert form annotates unavailable resources and remains usable when evaluation fails", async () => {
  installFleet(api as never, [node] as never);
  function Expert({ value, pending = false }: { value?: GPUCandidates; pending?: boolean }) {
    form = useDeployForm({ node_selection_mode: "manual", gpu_indexes: [] });
    return <I18nextProvider i18n={i18n}><DeploymentForm form={form}>
      <ResourceStep selectedNode={node} result={{ ok: false, gpu_candidates: value } as EvaluateResponse} evaluating={pending} />
    </DeploymentForm></I18nextProvider>;
  }
  const view = render(<Expert value={candidates(false)} />);
  const select = screen.getByRole("combobox", { name: t("resource.gpuSelection") });
  fireEvent.keyDown(select, { key: "ArrowDown", code: "ArrowDown" });
  const busy = await screen.findByText(/GPU 0 · Test GPU.*Resources unavailable/);
  assert.ok(!busy.closest("[role=option]")?.matches("[aria-disabled=true]"));
  fireEvent.click(busy);
  await waitFor(() => assert.deepEqual(form.getFieldValue("gpu_indexes"), [0]));
  view.rerender(<Expert pending />);
  fireEvent.keyDown(select, { key: "ArrowDown", code: "ArrowDown" });
  const unknown = await screen.findByText(/GPU 1 · Test GPU.*has not been evaluated/);
  assert.ok(!unknown.closest("[role=option]")?.matches("[aria-disabled=true]"));
});

test("multi-node selection keeps its inventory behavior without manual single-node feedback", async () => {
  installFleet(api as never, [node] as never);
  render(<I18nextProvider i18n={i18n}><DeploymentForm form={createDeployForm({ node_selection_mode: "manual", nnodes: 2 })}>
    <ResourceStep selectedNode={node} result={null} />
  </DeploymentForm></I18nextProvider>);
  fireEvent.keyDown(screen.getByRole("combobox", { name: t("resource.gpuSelection") }), { key: "ArrowDown", code: "ArrowDown" });
  const free = await screen.findByText("GPU 0 · Test GPU");
  assert.ok(!free.closest("[role=option]")?.matches("[aria-disabled=true]"));
});

test("scheduler-chosen GPUs of a pending answer or another node are not previewed", () => {
  const view = render(<Grid value={candidates(true)} automatic={[1]} pending />);
  const previewed = () => view.container.querySelectorAll(".is-auto-preview").length;
  assert.equal(previewed(), 0);
  view.rerender(<Grid value={candidates(true, "another-node")} automatic={[1]} />);
  assert.equal(previewed(), 0);
  view.rerender(<Grid value={candidates(true)} automatic={[1]} />);
  assert.equal(previewed(), 1);
});

test("manual node previews scheduler-chosen GPUs when none are pinned and switches cleanly on click", async () => {
  render(<Grid value={candidates(true)} automatic={[1]} />);
  const gpu0 = screen.getByRole("button", { name: "0" }) as HTMLButtonElement;
  const gpu1 = screen.getByRole("button", { name: "1" }) as HTMLButtonElement;
  assert.ok(!gpu0.classList.contains("is-auto-preview") && !gpu0.classList.contains("is-picked"));
  assert.ok(gpu1.classList.contains("is-auto-preview") && !gpu1.classList.contains("is-picked"));
  assert.match(gpu1.title, /Selected automatically by the scheduler/);

  const user = userEvent.setup({ document: dom.window.document });
  await user.click(gpu1);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [1]);
  assert.ok(gpu1.classList.contains("is-picked") && !gpu1.classList.contains("is-auto-preview"));

  await user.click(gpu1);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), []);
  assert.ok(gpu1.classList.contains("is-auto-preview") && !gpu1.classList.contains("is-picked"));
});

test("the picker identifies a VF's parent even when the two devices have unrelated PCI addresses", () => {
  const vf = { ...gpus[1], name: "P800 OAM VF", memory_total_bytes: 24 * 1024 ** 3, pcie_bdf: "0000:04:00.1", physical_function_bdf: "0000:03:00.0" };
  const options = gpuSelectOptions([gpus[0], vf], tc);
  assert.equal(nativeSliceLabel([vf], [vf.index], t), "SR-IOV · 24 GiB fixed · PF 0000:03:00.0");
  assert.equal(nativeSliceLabel([gpus[0]], [0], t), undefined);
  assert.match(options[1].label, /PF 0000:03:00\.0/);
  assert.doesNotMatch(options[0].label, /PF /);
});

const parent = { ...gpus[0], pcie_bdf: "0000:0a:00.0", schedulable: false };
const child = { ...gpus[1], index: 8, name: "P800 OAM VF", pcie_bdf: "0000:04:00.1",
  physical_function_bdf: "00000000:0A:00.0", memory_total_bytes: 24 * 1024 ** 3 };

test("VF tiles follow their physical GPU and preserve actual manual device indexes", async () => {
  const other = { ...gpus[1], pcie_bdf: "0000:05:00.0", schedulable: false };
  const sibling = { ...child, index: 11, pcie_bdf: "0000:04:00.4", schedulable: false };
  const second = { ...child, index: 9, pcie_bdf: "0000:06:00.1", physical_function_bdf: other.pcie_bdf };
  render(<Grid cards={[child, other, second, parent, sibling]} />);
  const group = screen.getByRole("group", { name: "GPU 0 · dGPU" });
  const tile = screen.getByRole("button", { name: "VF 8 24 GiB" });
  assert.equal(group.contains(tile), true);
  assert.equal(group.contains(screen.getByRole("button", { name: "VF 9 24 GiB" })), false);
  assert.equal((screen.getByRole("button", { name: "VF 11 24 GiB" }) as HTMLButtonElement).disabled, true);
  assert.equal((screen.getByRole("button", { name: "GPU 0 · dGPU" }) as HTMLButtonElement).disabled, true);
  await userEvent.setup({ document: dom.window.document }).click(tile);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [8]);
  assert.equal(tile.getAttribute("aria-pressed"), "true");
  fireEvent.click(tile);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), []);
});

test("automatic VF selection stays visible and read-only even without the parent inventory row", () => {
  render(<I18nextProvider i18n={i18n}><DeploymentForm form={createDeployForm({ node_selection_mode: "auto" })}>
    <GPUGrid node={{ ...node, gpus: [child, gpus[1]] }} automatic={[8]} />
  </DeploymentForm></I18nextProvider>);
  const group = screen.getByRole("group", { name: /00000000:0A:00.0/ });
  const tile = screen.getByRole("button", { name: "VF 8 24 GiB" }) as HTMLButtonElement;
  assert.equal(group.contains(tile), true);
  assert.equal(tile.disabled, true);
  assert.equal(tile.getAttribute("aria-pressed"), "true");
  assert.equal(group.contains(screen.getByRole("button", { name: "1" })), false);
});

test("named templates block incompatible devices in both pickers but allow clearing an old pin", async () => {
  const cards = [parent, gpus[1], child];
  const choices = (bad: number): GPUCandidates => ({ node_uuid: node.uuid, items: [1, 8].map(index =>
    index === bad ? { index, available: false, reason: { code: "chip_mismatch" } } : { index, available: true }) });
  const view = render(<Grid cards={cards} value={choices(1)} />);
  const pf = screen.getByRole("button", { name: "1" }) as HTMLButtonElement;
  const vf = screen.getByRole("button", { name: "VF 8 24 GiB" }) as HTMLButtonElement;
  assert.equal(pf.disabled, true);
  assert.match(pf.title, /does not match the selected template/);
  const user = userEvent.setup({ document: dom.window.document });
  await user.click(pf);
  await user.click(vf);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), [8]);
  view.rerender(<Grid cards={cards} value={choices(8)} />);
  assert.equal(pf.disabled, false);
  await user.click(vf);
  assert.deepEqual(form.getFieldValue("gpu_indexes"), []);
  assert.equal(vf.disabled, true);
  const options = gpuSelectOptions(cards, tc, { nodeUUID: node.uuid, candidates: choices(8), t });
  assert.equal(options[1].disabled, false);
  assert.equal(options[2].disabled, true);
  assert.match(options[2].label, /does not match the selected template/);
});

test("expert resource step clears vram_limit_gib when a native VF slice is selected", async () => {
  installFleet(api, [{ ...node, gpus: [gpus[0], child] }]);
  const stepForm = createDeployForm({
    node_selection_mode: "manual",
    node_uuid: node.uuid,
    gpu_indexes: [0],
    vram_limit_gib: 16,
  });
  const capability = { backend: "nvidia-logical", status: "ready" as const };
  render(
    <I18nextProvider i18n={i18n}>
      <DeploymentForm form={stepForm}>
        <ResourceStep
          selectedNode={{ ...node, gpus: [gpus[0], child] }}
          capability={capability}
          result={null}
        />
      </DeploymentForm>
    </I18nextProvider>,
  );
  assert.equal(stepForm.getFieldValue("vram_limit_gib"), 16);
  stepForm.setFieldValue("gpu_indexes", [8]);
  await waitFor(() => {
    assert.equal(stepForm.getFieldValue("vram_limit_gib"), undefined);
  });
  assert.ok(screen.getByText(/SR-IOV · 24 GiB fixed/));
});
