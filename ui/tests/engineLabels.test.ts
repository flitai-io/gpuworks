import assert from "node:assert/strict";
import test from "node:test";
import { engineDisplayName, engineLogo, engineOptionLabel } from "../src/engineLabels";

test("engine labels preserve the canonical identity", () => {
  assert.equal(engineDisplayName("vllm"), "vLLM");
  assert.equal(engineDisplayName("sglang"), "SGLang");
  assert.equal(engineDisplayName("callable"), "Callable");
  assert.equal(engineDisplayName("custom-engine"), "custom-engine");
  assert.equal(engineOptionLabel("sglang"), "SGLang · sglang");
  assert.equal(engineOptionLabel("callable"), "Callable · callable");
  assert.equal(engineOptionLabel("custom-engine"), "custom-engine");
});

test("only recognized engines with artwork resolve to bundled logos", () => {
  assert.equal(engineLogo(" vLLM "), "/assets/engine-logos/vllm.svg");
  assert.equal(engineLogo("SGLang"), "/assets/engine-logos/sglang.svg");
  for (const id of ["callable", "custom-engine", "constructor", "../other"]) {
    assert.equal(engineLogo(id), undefined);
  }
});
