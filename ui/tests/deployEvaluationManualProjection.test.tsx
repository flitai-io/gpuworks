import { dom } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";

const { act, cleanup, screen, waitFor } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const {
  getHarnessContext,
  installEvaluate,
  mountEvaluationHarness,
  quickParams,
  resetHarnessContext,
} = await import("./helpers/deployEvaluationProjection.tsx");

const originalEvaluate = api.evaluate;
afterEach(() => {
  cleanup();
  resetHarnessContext();
  api.evaluate = originalEvaluate;
});
after(() => dom.window.close());

test("manual preview values do not become structured quick-param overrides", async () => {
  const requests = installEvaluate((request) => {
    const overrides = request.container_overrides as
      | { command_mode?: string }
      | undefined;
    if (overrides?.command_mode === "manual") {
      return {
        ok: true,
        form_values: { dtype: "float16", gpu_memory_utilization: 0.8 },
      };
    }
    const quick = quickParams(request);
    const isTemplate = request.template_spec_name === "bf16";
    return {
      ok: true,
      form_values: {
        dtype: Object.hasOwn(quick, "dtype")
          ? quick.dtype
          : isTemplate ? "bfloat16" : "auto",
        gpu_memory_utilization: Object.hasOwn(quick, "gpu_memory_utilization")
          ? quick.gpu_memory_utilization
          : isTemplate ? 0.75 : 0.9,
      },
    };
  });

  mountEvaluationHarness({
    initialValues: { model_id: 17, engine: "vllm", command_mode: "engine" },
  });
  await waitFor(() => {
    assert.ok(requests.some((request) => {
      const overrides = request.container_overrides as
        | { command_mode?: string }
        | undefined;
      return overrides?.command_mode !== "manual";
    }));
    assert.equal(getHarnessContext().evaluation.evaluating, false);
    assert.equal((screen.getByLabelText("dtype") as HTMLInputElement).value, "auto");
    assert.equal((screen.getByLabelText("GPU memory") as HTMLInputElement).value, "0.9");
  });

  act(() => {
    getHarnessContext().form.setFieldValue("command_mode", "manual");
  });
  await waitFor(() => {
    assert.ok(requests.some((request) => {
      const overrides = request.container_overrides as
        | { command_mode?: string }
        | undefined;
      return overrides?.command_mode === "manual";
    }));
    assert.equal(getHarnessContext().evaluation.evaluating, false);
    assert.equal((screen.getByLabelText("dtype") as HTMLInputElement).value, "auto");
    assert.equal((screen.getByLabelText("GPU memory") as HTMLInputElement).value, "0.9");
  });
  act(() => {
    getHarnessContext().form.setFieldValue("command_mode", "engine");
  });
  const user = (await import("@testing-library/user-event")).default.setup({
    document: dom.window.document,
  });
  await user.click(screen.getByRole("button", { name: "Select BF16 template" }));
  await waitFor(() => {
    const templateRequest = requests.find((request) => request.template_spec_name === "bf16");
    assert.ok(templateRequest);
    assert.equal(Object.hasOwn(quickParams(templateRequest), "dtype"), false);
    assert.equal((screen.getByLabelText("dtype") as HTMLInputElement).value, "bfloat16");
  });
});

// A refused template launch leaves the deployer a manual command to write.
// Each edit is evaluated again (the create waits while evaluating), and the
// answer does not replace the text the deployer typed.
test("a manual command typed after a refused evaluation is evaluated and kept", async () => {
  const command = "python serve.py --port ${GPUWORKS_API_PORT}";
  const requests = installEvaluate((request) => {
    const overrides = request.container_overrides as
      | { command_mode?: string; cmd_display?: string }
      | undefined;
    if (overrides?.command_mode === "manual" && overrides.cmd_display === command) {
      return { ok: true, form_values: { dtype: "auto" } };
    }
    return {
      ok: false, can_edit_refused_command: true,
      errors: [{ field: "", code: "LAUNCH_TEMPLATE_VARIABLE_MISSING", params: { engine: "callable", missing: ["${GPUWORKS_API_PORT}"] } }],
    };
  });
  mountEvaluationHarness({
    initialValues: { model_id: 17, engine: "callable", command_mode: "engine" },
  });
  await waitFor(() => {
    assert.equal(getHarnessContext().evaluation.evaluating, false);
    assert.ok(getHarnessContext().evaluation.error?.includes("LAUNCH_TEMPLATE_VARIABLE_MISSING"));
  });

  act(() => {
    getHarnessContext().form.setFieldsValue({ command_mode: "manual", container_cmd: command });
  });
  assert.equal(getHarnessContext().evaluation.evaluating, true, "the edited draft is being evaluated");
  await waitFor(() => {
    const manual = requests.find((request) =>
      (request.container_overrides as { command_mode?: string } | undefined)?.command_mode === "manual");
    assert.equal((manual?.container_overrides as { cmd_display?: string } | undefined)?.cmd_display, command);
    assert.equal(getHarnessContext().evaluation.evaluating, false);
    assert.equal(getHarnessContext().evaluation.error, null);
  });
  assert.equal(getHarnessContext().form.getFieldValue("container_cmd"), command);
});
