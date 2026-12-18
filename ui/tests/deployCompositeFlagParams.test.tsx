import assert from "node:assert/strict";
import fs from "node:fs";
import { register } from "node:module";
import { pathToFileURL } from "node:url";
import { after, afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import type { CompositeFlagParam, EngineProfile, EvaluateResponse } from "../src/api.ts";
import { engineProfiles } from "./helpers/engineFixture.ts";
import { fakeFleet } from "./helpers/fakeFleet.ts";
import { fakeModels } from "./helpers/fakeModels.ts";
import { list } from "./helpers/listPage.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

register(pathToFileURL(new URL("./deploySleepableCssHook.mjs", import.meta.url).pathname));

const closeChannels = trackMessageChannels();
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of [
  "window", "document", "navigator", "HTMLElement", "HTMLInputElement", "HTMLTextAreaElement", "SVGElement",
  "Element", "Node", "MutationObserver", "ShadowRoot", "KeyboardEvent", "Document", "HTMLBodyElement",
] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", {
  value: (element: Element) => dom.window.getComputedStyle(element),
  configurable: true,
});
Object.defineProperty(dom.window, "matchMedia", {
  configurable: true,
  value: () => ({
    matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {},
    dispatchEvent: () => false,
  }),
});
Object.defineProperty(dom.window, "CSS", { value: { escape: (text: string) => text.replace(/([^\w-])/g, "\\$1") }, configurable: true });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });

const read = (lang: string, ns: string) =>
  JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/${lang}/${ns}.json`, import.meta.url), "utf8"));
const deployLocale = read("en", "deploy");
const commonLocale = read("en", "common");
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: { en: { deploy: deployLocale, common: commonLocale, deployments: read("en", "deployments") } },
  defaultNS: "common",
  interpolation: { escapeValue: false },
});

const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const { MemoryRouter, Route, Routes } = await import("react-router-dom");
const { default: userEvent } = await import("@testing-library/user-event");
const { ConfigProvider } = await import("antd");
const { api } = await import("../src/api.ts");
const { default: DeployPage } = await import("../src/pages/DeployPage.tsx");
const { effectiveCompositeFlagParams } = await import("../src/pages/deploy/deployParamApplicability.ts");

const vllm = engineProfiles.find((profile) => profile.name === "vllm")!;
const speculativeSpecs = vllm.param_specs!.filter((spec) => spec.flag === "--speculative-config");
const gpuMemSpec = vllm.param_specs!.find((spec) => spec.key === "gpu_memory_utilization")!;
const profile: EngineProfile = {
  ...vllm,
  quick_form_keys: ["gpu_memory_utilization", "speculative_algorithm"],
  param_specs: [gpuMemSpec, ...speculativeSpecs],
};
const node = {
  uuid: "node-uuid-1", hostname: "gpu3", state: "online", gpu_count: 1, gpu_vendor: "nvidia",
  gpus: [{ index: 0, name: "NVIDIA GeForce RTX 2080 Ti", vendor: "nvidia", schedulable: true }],
} as never;
const model = {
  id: 3, name: "Qwen/Qwen3-0.6B", source: "modelscope", source_id: "Qwen/Qwen3-0.6B",
  input_modalities: ["text"], weight_bytes: 1_500_000_000, operations: [{ type: "openai.chat", endpoint: "/v1/chat/completions" }],
  nodes: [{ node_uuid: "node-uuid-1", state: "present" }],
} as never;

const specJSON = `{"method":"mtp","num_speculative_tokens":3}`;
const customArgs = `--block-size 1024 --speculative-config '${specJSON}'`;
const compositeItems: CompositeFlagParam[] = speculativeSpecs.map((spec) => ({
  key: spec.key,
  flag: "--speculative-config",
  value: specJSON,
  source: "extra_args",
}));

const originals = new Map<string, unknown>();
function stub<K extends keyof typeof api>(name: K, fn: (typeof api)[K]) {
  if (!originals.has(name)) originals.set(name, api[name]);
  (api as Record<string, unknown>)[name] = fn;
}

afterEach(() => {
  cleanup();
  for (const [name, fn] of originals) (api as Record<string, unknown>)[name] = fn;
  originals.clear();
});

after(() => {
  closeChannels();
  dom.window.close();
});

test("effectiveCompositeFlagParams keeps draft ownership before materialization and clears once removed", () => {
  assert.deepEqual(effectiveCompositeFlagParams(null, compositeItems), compositeItems);
  // Pre-materialization error omits form_values: preserve draft ownership.
  assert.deepEqual(
    effectiveCompositeFlagParams({ ok: false, argv: [], image: "", warnings: [], template_deviated: false }, compositeItems),
    compositeItems,
  );
  // Materialized evaluation with empty composite_flag_params clears draft ownership.
  assert.deepEqual(
    effectiveCompositeFlagParams(
      { ok: true, argv: [], image: "", warnings: [], template_deviated: false, form_values: { extra_args: "" } },
      compositeItems,
    ),
    [],
  );
});

test("edit page renders server composite_flag_params in quick and expert views and surfaces LAUNCH_CONFIG_CONFLICT", async () => {
  const draft = {
    deployment: {
      model_id: 3, name: "mtp-svc", served_name: "mtp-svc", engine: "vllm", target_vendor: "nvidia",
      placement_mode: "manual", node_uuid: "node-uuid-1", image: "vllm/vllm-openai:latest",
      replicas: 1, nnodes: 1, extra_args: customArgs,
      quick_params: { gpu_memory_utilization: 0.9 },
      placement: { tp: 1, gpus: [0] },
    },
    revision: "rev-1",
    locked: ["model_id", "engine", "target_vendor", "name", "served_name", "nnodes"],
    extra_arg_param_keys: speculativeSpecs.map((spec) => spec.key),
    composite_flag_params: compositeItems,
  };

  stub("engines", async () => list([profile]));
  stub("nodeFacets", async () => fakeFleet([node]));
  stub("node", async () => node);
  stub("models", async () => fakeModels([model]));
  stub("model", async () => model);
  stub("inferenceTemplateIndex", async () => list([]));
  stub("imageVersions", async () => list([]));
  stub("images", async () => list([]));
  stub("settings", async () => ({} as never));
  stub("routingPolicies", async () => list([]));
  stub("deploymentDraft", async () => draft as never);
  stub("deployment", async () => ({ id: 42, state: "running" } as never));
  stub("evaluate", async (body: Record<string, unknown>): Promise<EvaluateResponse> => {
    const quick = (body.quick_params ?? {}) as Record<string, unknown>;
    const extra = String(body.extra_args ?? "");
    const hasSpeculativeFlag = extra.includes("--speculative-config");
    if (hasSpeculativeFlag && quick.speculative_algorithm) {
      return {
        ok: false,
        argv: [],
        image: "vllm/vllm-openai:latest",
        warnings: [],
        template_deviated: false,
        errors: [
          {
            field: "speculative_algorithm",
            code: "LAUNCH_CONFIG_CONFLICT",
            params: {
              key: "speculative_algorithm",
              flag: "--speculative-config",
              field_value: quick.speculative_algorithm,
              extra_value: specJSON,
            },
          },
        ],
      };
    }
    return {
      ok: true,
      argv: ["--speculative-config", specJSON],
      image: "vllm/vllm-openai:latest",
      warnings: [],
      template_deviated: false,
      form_values: { gpu_memory_utilization: 0.9, extra_args: extra },
      composite_flag_params: hasSpeculativeFlag ? compositeItems : undefined,
    };
  });

  render(
    <ConfigProvider theme={{ hashed: false }}>
      <I18nextProvider i18n={i18n}>
        <MemoryRouter initialEntries={["/deploy?edit=42"]}>
          <Routes>
            <Route path="/deploy" element={<DeployPage />} />
          </Routes>
        </MemoryRouter>
      </I18nextProvider>
    </ConfigProvider>,
  );

  // Quick mode shows active custom-args ownership instead of a disabled switch.
  await waitFor(() => {
    assert.ok(screen.getByText("Custom args"));
    assert.ok(screen.getAllByText("Set in custom args (--speculative-config)").length >= 1);
    assert.ok(screen.getAllByText(specJSON).length >= 1);
  });

  // Switch to Expert -> Performance tab: speculative fields show custom-args ownership
  // instead of blank inputs, and typing a conflicting value surfaces LAUNCH_CONFIG_CONFLICT.
  const user = userEvent.setup();
  await user.click(screen.getByText(deployLocale.page.mode.expert));
  await user.click(screen.getByRole("tab", { name: deployLocale.page.step.performance }));

  await waitFor(() => {
    assert.ok(screen.getAllByPlaceholderText("Set in custom args (--speculative-config)").length >= 2);
  });

  const algoInput = screen.getByLabelText("Speculative Decoding Algorithm");
  await user.type(algoInput, "mtp");

  await waitFor(() => {
    assert.ok(
      screen.getByText(
        `The form sets speculative_algorithm to mtp while the extra arguments set --speculative-config to ${specJSON}. Keep only one of them.`,
      ),
    );
  });
});
