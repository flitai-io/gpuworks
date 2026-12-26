import React from "react";
import { dom } from "./dom.ts";

dom.window.HTMLElement.prototype.setPointerCapture = () => {};
dom.window.HTMLElement.prototype.releasePointerCapture = () => {};
const { render, screen } = await import("@testing-library/react");
import type { DeployFormInstance } from "../../src/ui-kit/form/DeployForm.tsx";
const { useDeployForm, useDeployWatch, DeployField, DeployForm: DeploymentForm } = await import("../../src/ui-kit/form/DeployForm.tsx");
const { Button } = await import("../../src/components/ui/button.tsx");
const { Input } = await import("../../src/components/ui/input.tsx");
const { Textarea } = await import("../../src/components/ui/textarea.tsx");
const { NumberInput } = await import("../../src/ui-kit/NumberInput.tsx");
const { Switch } = await import("../../src/components/ui/switch.tsx");
const { I18nextProvider } = await import("react-i18next");
const { api } = await import("../../src/api.ts");
const useDeployEvaluation = (
  await import("../../src/pages/deploy/useDeployEvaluation.ts")
).default;
const { buildPayload } = await import("../../src/pages/deploy/deployHelpers.ts");
const { i18n } = await (await import("./dom.ts")).createI18n(["deploy", "common"]);

export const flowProfile = {
  name: "vllm",
  quick_form_keys: [
    "dtype",
    "gpu_memory_utilization",
    "enable_prefix_caching",
    "cpu_offload_gb",
    "max_model_len",
  ],
  param_specs: [
    {
      key: "dtype",
      flag: "--dtype",
      type: "enum",
      control: "select",
      enum: ["auto", "bfloat16", "float16"],
      engines: ["vllm"],
    },
    {
      key: "gpu_memory_utilization",
      flag: "--gpu-memory-utilization",
      type: "number",
      control: "slider",
      default: 0.9,
      min: 0.7,
      max: 0.98,
      step: 0.01,
      engines: ["vllm"],
    },
    {
      key: "enable_prefix_caching",
      flag: "--enable-prefix-caching",
      flag_off: "--no-enable-prefix-caching",
      type: "boolean",
      control: "switch",
      default: true,
      engines: ["vllm"],
    },
    {
      key: "cpu_offload_gb",
      flag: "--cpu-offload-gb",
      type: "number",
      control: "number",
      min: 0,
      step: 1,
      engines: ["vllm"],
    },
    {
      key: "max_model_len",
      flag: "--max-model-len",
      type: "integer",
      control: "number",
      min: 1,
      engines: ["vllm"],
    },
  ],
} as never;

type HarnessContext = {
  form: DeployFormInstance;
  evaluation: ReturnType<typeof useDeployEvaluation>;
};

let harnessContext: HarnessContext | undefined;

function templateIdentity(name: string) {
  return {
    template_id: 31,
    template_spec_source: "upstream",
    template_spec_name: name,
  };
}

function EvaluationHarness({
  initialValues = { model_id: 17, engine: "vllm", command_mode: "engine" },
  create,
}: {
  initialValues?: Record<string, unknown>;
  create?: (payload: Record<string, unknown>) => void;
}) {
  const instance = useDeployForm(initialValues);
  const signal = useDeployWatch([], { form: instance, preserve: true });
  const evaluation = useDeployEvaluation({
    form: instance,
    signal,
    buildPayload: () =>
      buildPayload(instance.getFieldsValue(true), flowProfile).payload,
    translate: (key) => key,
  });
  harnessContext = { form: instance, evaluation };
  return (
    <DeploymentForm
      form={instance}
      onValuesChange={(changed) => evaluation.noteDraftChanged(changed)}
    >
      <DeployField name="dtype" label="dtype">
        <Input aria-label="dtype" />
      </DeployField>
      <DeployField name="gpu_memory_utilization" label="GPU memory">
        <NumberInput aria-label="GPU memory" />
      </DeployField>
      <DeployField name="enable_prefix_caching" label="Prefix caching" valuePropName="checked">
        <Switch labelVisibility="sr-only" label="Prefix caching" />
      </DeployField>
      <DeployField name="cpu_offload_gb" label="CPU weight offload">
        <NumberInput aria-label="CPU weight offload" min={0} />
      </DeployField>
      <DeployField name="max_model_len" label="Maximum context">
        <NumberInput aria-label="Maximum context" min={1} />
      </DeployField>
      <DeployField name="extra_args" label="Custom arguments">
        <Textarea aria-label="Custom arguments" />
      </DeployField>
      <Button onClick={() => instance.setFieldsValue(templateIdentity("bf16"))}>
        Select BF16 template
      </Button>
      <Button onClick={() => instance.setFieldsValue(templateIdentity("fp16"))}>
        Select FP16 template
      </Button>
      {create && (
        <Button
          onClick={() =>
            create(buildPayload(instance.getFieldsValue(true), flowProfile).payload)
          }
        >
          Create snapshot
        </Button>
      )}
    </DeploymentForm>
  );
}

export function mountEvaluationHarness(
  options: {
    initialValues?: Record<string, unknown>;
    create?: (payload: Record<string, unknown>) => void;
  } = {},
) {
  render(
    <I18nextProvider i18n={i18n}>
      <EvaluationHarness {...options} />
    </I18nextProvider>,
  );
  return () => harnessContext!;
}

export function installEvaluate(
  answer: (request: Record<string, unknown>) => Promise<unknown> | unknown,
) {
  const requests: Record<string, unknown>[] = [];
  api.evaluate = (async (payload: Record<string, unknown>) => {
    const request = structuredClone(payload);
    requests.push(request);
    return answer(request);
  }) as typeof api.evaluate;
  return requests;
}

export function quickParams(request: Record<string, unknown>) {
  return (request.quick_params ?? {}) as Record<string, unknown>;
}

export async function clickButton(name: string) {
  const user = (await import("@testing-library/user-event")).default.setup({
    document: dom.window.document,
  });
  await user.click(screen.getByRole("button", { name }));
}

export function getHarnessContext() { return harnessContext!; }
export function resetHarnessContext() { harnessContext = undefined; }
