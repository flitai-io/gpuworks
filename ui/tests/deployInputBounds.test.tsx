import { createI18n, dom } from "./helpers/dom.ts";
import { engineProfiles } from "./helpers/engineFixture.ts";
import { installFleet } from "./helpers/fakeFleet.ts";
import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import React from "react";
import { I18nextProvider } from "react-i18next";

const { cleanup, fireEvent, render, screen } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const { DeployForm } = await import("../src/ui-kit/form/DeployForm.tsx");
const { createDeployForm } = await import("../src/ui-kit/form/deployFormStore.ts");
const { default: Resource } = await import("../src/pages/deploy/DeployResourceStep.tsx");
const { default: Pd } = await import("../src/pages/deploy/DeployPdSection.tsx");
const { default: Overrides } = await import("../src/pages/deploy/ContainerOverridesEditor.tsx");
const { default: Param } = await import("../src/pages/deploy/DeployParamField.tsx");
const { buildPayload } = await import("../src/pages/deploy/deployHelpers.ts");
const { i18n, locale } = await createI18n(["common", "deploy", "nodes", "images"]);
const profile = engineProfiles.find(row => row.name === "vllm")!;
const { resource, catalog, containerOverrides, pd } = locale.deploy;
const original = { ...api };
afterEach(() => { cleanup(); Object.assign(api, original); });

function mount(fields: React.ReactNode, values: Record<string, unknown> = {}) {
  installFleet(api, []);
  const form = createDeployForm({ engine: "vllm", node_selection_mode: "auto", ...values });
  render(<I18nextProvider i18n={i18n}><DeployForm form={form}>{fields}</DeployForm></I18nextProvider>);
  return form;
}

for (const [name, key, nnodes, input, bound] of [
  [resource.nodeCount, "nnodes", 2, 17, 16],
  [resource.masterPort, "master_port", 2, 80, 1024],
  [catalog.replicas, "replicas", 1, 33, 32],
  [resource.tensorParallel, "tp", 2, 0, 1],
  [resource.pipelineParallel, "pp", 2, 0, 1],
  [containerOverrides.startTimeout, "start_timeout_sec", 1, 30, 60],
  ["Disk Tier Capacity (GiB)", "kv_disk_limit_gib", 1, 0, 1],
] as const) {
  test(key + " keeps out-of-range input local and settles on blur and Enter", () => {
    const field = key === "start_timeout_sec" ? <Overrides /> : key === "kv_disk_limit_gib"
      ? <Param spec={profile.param_specs!.find(item => item.key === key)!} />
      : <Resource profile={profile} result={null} />;
    const form = mount(field, { nnodes, kv_disk_offload: true });
    const control = screen.getByLabelText(name) as HTMLInputElement;
    const valid = key === "master_port" ? 3000 : key === "start_timeout_sec" ? 120 : 3;
    for (const action of ["blur", "Enter"]) {
      fireEvent.change(control, { target: { value: String(valid) } });
      fireEvent.change(control, { target: { value: String(input) } });
      assert.equal(control.value, String(input));
      assert.equal(form.getFieldValue(key), valid);
      if (action === "blur") fireEvent.blur(control);
      else fireEvent.keyDown(control, { key: "Enter" });
      assert.equal(control.value, String(bound));
      assert.equal(form.getFieldValue(key), bound);
    }
  });
}

test("PD role degrees settle at the engine minima", () => {
  const form = mount(<Pd profile={profile} result={null} />, { pd_mode: "vllm-nixl-ucx", target_vendor: "nvidia" });
  for (const key of ["tp", "pp"]) {
    const control = screen.getByLabelText(i18n.t("deploy:pd." + key + "Aria", { role: pd.role.decode }));
    const path = ["pd_roles", "decode", key];
    fireEvent.change(control, { target: { value: "2" } });
    fireEvent.change(control, { target: { value: "0" } });
    assert.equal(form.getFieldValue(path), 2);
    fireEvent.blur(control);
    assert.equal(form.getFieldValue(path), 1);
  }
});

test("pasting Docker arguments preserves spaces on nonblank lines in the request", () => {
  const form = mount(<Overrides />);
  const input = screen.getByLabelText(containerOverrides.dockerArgs);
  fireEvent.paste(input, { clipboardData: { getData: () => "--label=team=red  \r\n  \n--log-driver=json-file" } });
  fireEvent.blur(input);
  const { payload } = buildPayload(form.getFieldsValue(true), profile);
  assert.deepEqual(payload.container_overrides, { docker_args: ["--label=team=red  ", "--log-driver=json-file"] });
});

test("dragging GPU memory utilization sends exactly the displayed decimal", () => {
  const key = "gpu_memory_utilization";
  const form = mount(<Param spec={profile.param_specs!.find(item => item.key === key)!} />);
  const track = document.querySelector<HTMLElement>('[data-slot="slider-track-control"]')!;
  Object.defineProperty(track, "offsetWidth", { value: 990 });
  track.getBoundingClientRect = () => new dom.window.DOMRect(0, 0, 990, 36);
  track.setPointerCapture = () => {};
  track.releasePointerCapture = () => {};
  fireEvent(track, new dom.window.MouseEvent("pointerdown", { bubbles: true, clientX: 580 }));
  fireEvent(track, new dom.window.MouseEvent("pointerup", { bubbles: true, clientX: 580 }));
  screen.getByText("0.58");
  assert.equal(form.getFieldValue(key), 0.58);
});
