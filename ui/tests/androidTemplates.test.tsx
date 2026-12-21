import test from "node:test";
import assert from "node:assert/strict";
import React from "react";
import { createI18n } from "./helpers/dom.ts";

await createI18n(["inferenceTemplates"]);
const { render, cleanup } = await import("@testing-library/react");
const { AndroidTemplates } = await import("../src/pages/inferenceTemplates/AndroidTemplates.tsx");
const { unifiedMemory, vendorForFramework } = await import("../src/vendors.ts");

test("Android profiles expose a start command only for installed-engine choices", () => {
  const profile = { id: "qwen4-35b-a3b-q2k", engine: "MobiInfer", arch_id: "SM8850",
    name: "Qwen4 Q2_K", operation: "openai.chat", repo: "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q2k",
    model_file: "models/qwen4-les-hexagon.gguf", start: "start" };
  const { container } = render(<AndroidTemplates expanded items={[profile,
    { ...profile, id: "qwen4-35b-a3b", name: "Qwen4 Q3_K", repo: "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q3k-compact", start: undefined },
  ]} />);
  try {
    assert.equal(container.querySelector("details")?.open, true);
    assert.equal(container.querySelectorAll("article").length, 2);
    assert.equal(container.querySelector("a")?.href, "https://www.modelscope.cn/models/" + profile.repo);
    assert.equal(container.textContent?.match(/python3 phone.py SERIAL start/g)?.length, 1);
    assert.equal(container.textContent?.includes("Upstream reference"), true);
    assert.equal(vendorForFramework("hexagon"), "qualcomm");
    assert.equal(unifiedMemory("qualcomm"), true);
    assert.equal(unifiedMemory("nvidia"), false);
  } finally { cleanup(); }
});
