import test from "node:test";
import assert from "node:assert/strict";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

const { i18n } = await createI18n(["deploy", "common"]);
const { render, fireEvent, cleanup, screen, waitFor } = await import("@testing-library/react");
const { MemoryRouter } = await import("react-router-dom");
const { AndroidReplica } = await import("../src/pages/deploy/AndroidReplica.tsx");
const { openNodePicker } = await import("./helpers/nodePicker.ts");
const { Form } = await import("antd");
const { api } = await import("../src/api.ts");

test("Android deployment offers only installed weights and recognizes an existing replica", async () => {
  const profile = { id: "qwen4-35b-a3b-q2k", engine: "MobiInfer", arch_id: "SM8850",
    name: "Qwen4 Q2_K", operation: "openai.chat", repo: "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q2k",
    model_file: "models/qwen4-les-hexagon.gguf", start: "start" };
  const original = { nodesPage: api.nodesPage, deploymentsPage: api.deploymentsPage };
  api.nodesPage = async query => {
    assert.deepEqual(query.label, ["gpuworks.ai/vendor=qualcomm"]);
    return { items: [{ uuid: "phone1", name: "Phone", android_models: [profile.id] }, { uuid: "other", name: "Other", android_models: ["qwen4-35b-a3b-q40"] }], total: 2, page: 1, page_size: 50 } as never;
  };
  api.deploymentsPage = async query => {
    assert.equal(query.q, "phone1");
    return { items: [{ id: 1, node_uuid: "phone1", engine: "mobiinfer" }], total: 1, page: 1, page_size: 10 } as never;
  };
  try {
    render(<I18nextProvider i18n={i18n}><MemoryRouter><Form>
      <AndroidReplica vendor="qualcomm" profile={profile} model={{id: 3, android_profile: profile.id, android_health_checkable: true} as never}
        health={() => ({})} />
    </Form></MemoryRouter></I18nextProvider>);
    await openNodePicker(screen.getByRole("combobox"));
    assert.equal((await screen.findByRole("option", {name: "Other"})).getAttribute("aria-disabled"), "true");
    fireEvent.click(screen.getByRole("option", {name: "Phone"}));
    await waitFor(() => assert.equal(screen.queryByRole("button", { name: "Manage existing deployment" }) !== null, true));
    assert.equal(document.body.textContent?.includes("Qwen4 Q2_K"), true);
  } finally {
    cleanup();
    Object.assign(api, original);
  }
});
