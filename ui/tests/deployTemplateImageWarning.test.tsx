import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import type { EvaluateResponse, ProductWarning } from "../src/api.ts";
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { useDeployForm, DeployField, DeployForm: DeploymentForm } = await import("../src/ui-kit/form/DeployForm.tsx");
const Summary = (await import("../src/pages/deploy/DeployStepSummary.tsx")).default;
afterEach(cleanup);
after(() => dom.window.close());

const templateImage = "quay.io/ascend/vllm-ascend:v0.32.0rc1";
const chosenImage = "quay.io/ascend/vllm-ascend:glm5.3-910b";

function evaluated(warnings: ProductWarning[]): EvaluateResponse {
  return { ok: true, warnings } as never;
}

// The summary with a form whose image is the chosen one; returns the form.
function renderSummary(i18n: Parameters<typeof I18nextProvider>[0]["i18n"], result: EvaluateResponse) {
  let form: ReturnType<typeof useDeployForm> | undefined;
  function Harness() {
    const instance = useDeployForm({ image: chosenImage });
    form = instance;
    return (
      <DeploymentForm form={instance}>
        <DeployField name="image" hidden><input /></DeployField>
        <Summary result={result} error={null} loading={false} />
      </DeploymentForm>
    );
  }
  render(<I18nextProvider i18n={i18n}><Harness /></I18nextProvider>);
  return () => form!;
}

for (const language of ["en", "zh"] as const) {
  test(`parser warnings name the selected image and the tokenizer markers (${language})`, async () => {
    const { i18n } = await createI18n(["deploy"], language);
    const image = "gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1";
    renderSummary(i18n, evaluated([
      { code: "IMAGE_PARSER_UNSUPPORTED", params: { image, parser: "qwen4" } },
      { code: "REASONING_PARSER_TOKENS_UNVERIFIED", params: { parser: "qwen3" } },
    ]));
    const text = screen.getAllByRole("alert").map((a) => a.textContent).join(" ");
    for (const value of [image, "qwen4", "qwen3", "<think>", "</think>"]) {
      assert.ok(text.includes(value), text);
    }
    assert.match(text, language === "en" ? /tokenizer/ : /分词器/);
  });

  test(`a template run on another image says where its arguments were validated and restores that image (${language})`, async () => {
    const { i18n } = await createI18n(["deploy"], language);
    const form = renderSummary(i18n, evaluated([{ code: "TEMPLATE_IMAGE_OVERRIDDEN", params: { image: templateImage, requested: chosenImage } }]));
    const alert = screen.getByRole("alert");
    assert.match(alert.textContent ?? "", language === "en"
      ? /The template's arguments were validated on quay\.io\/ascend\/vllm-ascend:v0\.32\.0rc1; another image may not accept them and fail to start\./
      : /模板参数是在 quay\.io\/ascend\/vllm-ascend:v0\.32\.0rc1 上验证的，换用其他镜像可能因参数不被支持而无法启动。/);
    assert.doesNotMatch(alert.textContent ?? "", /\{\{|TEMPLATE_IMAGE_OVERRIDDEN/);
    const restore = screen.getByRole("button", { name: language === "en" ? "Restore template image" : "恢复模板镜像" });
    await userEvent.setup().click(restore);
    await waitFor(() => assert.equal(form().getFieldValue("image"), templateImage));
  });
}

test("the restore action is reachable from the keyboard", async () => {
  const { i18n } = await createI18n(["deploy"]);
  const form = renderSummary(i18n, evaluated([{ code: "TEMPLATE_IMAGE_OVERRIDDEN", params: { image: templateImage, requested: chosenImage } }]));
  const user = userEvent.setup();
  const restore = screen.getByRole("button", { name: "Restore template image" });
  restore.focus();
  assert.equal(document.activeElement, restore);
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(form().getFieldValue("image"), templateImage));
});

test("a patched template's warning offers the same restore, and an image warning without the template's image offers none", async () => {
  const { i18n } = await createI18n(["deploy"]);
  const form = renderSummary(i18n, evaluated([
    { code: "TEMPLATE_IMAGE_PINNED_BY_RUNTIME_PATCH", params: { image: templateImage, requested: chosenImage } },
    { code: "IMAGE_OVERRIDE_UNVERIFIED", params: { image: chosenImage } },
  ]));
  assert.equal(screen.getAllByRole("alert").length, 2);
  const restores = screen.getAllByRole("button", { name: "Restore template image" });
  assert.equal(restores.length, 1, "only the warning that names the template's image offers it");
  await userEvent.setup().click(restores[0]);
  await waitFor(() => assert.equal(form().getFieldValue("image"), templateImage));
});

test("no warning, no restore action", async () => {
  const { i18n } = await createI18n(["deploy"]);
  renderSummary(i18n, evaluated([]));
  assert.equal(screen.queryByRole("button", { name: "Restore template image" }), null);
  assert.equal(screen.queryByRole("alert"), null);
});

test("deployLayout.css stacks narrow evaluation alert actions beneath their copy", async () => {
  const { i18n } = await createI18n(["deploy"], "en");
  renderSummary(i18n, evaluated([{ code: "TEMPLATE_IMAGE_OVERRIDDEN", params: { image: templateImage, requested: chosenImage } }]));
  const alert = screen.getByRole("alert");
  const action = screen.getByRole("button", { name: "Restore template image" }).closest('[data-slot="alert-action"]');
  assert.ok(action, "restore button sits inside alert-action slot");
  const css = readFileSync(new URL("../src/pages/deploy/deployLayout.css", import.meta.url), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
  assert.match(css, /\.deploy-step-summary\s*\{[^}]*container:\s*deploy-step-summary\s*\/\s*inline-size;/);
  const start = css.search(/@container\s+deploy-step-summary\s*\(max-width:\s*\d+px\)\s*\{/);
  assert.ok(start >= 0, "deployLayout.css defines a named @container block for deploy-step-summary");
  const open = css.indexOf("{", start);
  let depth = 0;
  let end = -1;
  for (let i = open; i < css.length; i++) {
    if (css[i] === "{") depth += 1;
    else if (css[i] === "}") {
      depth -= 1;
      if (depth === 0) { end = i; break; }
    }
  }
  assert.ok(end > open, "@container block closes cleanly");
  const block = css.slice(open + 1, end);
  const rules = [...block.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([, sel, decls]) => ({ sel: sel.trim(), decls }));
  const alertWithIconRule = rules.find((r) => /grid-template-columns:\s*auto\s+minmax\(0,\s*1fr\)/.test(r.decls));
  const actionStackRule = rules.find((r) => /grid-row:\s*auto/.test(r.decls));
  const actionWithIconRule = rules.find((r) => /grid-column-start:\s*2\b/.test(r.decls));
  assert.ok(alertWithIconRule, "@container overrides alert grid columns when icon is present");
  assert.ok(actionStackRule, "@container resets alert-action grid-row to stack beneath copy");
  assert.ok(actionWithIconRule, "@container aligns alert-action with column 2 when icon is present");
  assert.equal(alert.matches(alertWithIconRule.sel), true, "rendered warning alert matches icon-grid selector");
  assert.equal(action.matches(actionStackRule.sel), true, "rendered alert action matches stack selector");
  assert.equal(action.matches(actionWithIconRule.sel), true, "rendered alert action matches icon-aligned selector");
});
