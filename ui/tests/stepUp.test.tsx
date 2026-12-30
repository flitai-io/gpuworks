import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });
const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["settings", "common"]);
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { cancelStepUp, onStepUpChallenge, requestStepUp } = await import("../src/stepUp.ts");
const { default: StepUpDialog } = await import("../src/components/StepUpDialog.tsx");
const { fetchWithStepUp } = await import("../src/api/http.ts");
const { sendFile } = await import("../src/api/client/transport.ts");

const originalFetch = globalThis.fetch;

afterEach(() => {
  cancelStepUp();
  cleanup();
  globalThis.fetch = originalFetch;
});
after(() => closeChannels());

test("stepUp coordinator deduplicates concurrent requests and cancels on unmount or cancelStepUp", async () => {
  // No mounted listener resolves immediately to false.
  assert.equal(await requestStepUp(["password"]), false);

  const seen: string[][] = [];
  const off = onStepUpChallenge((ch) => {
    if (ch) seen.push(ch.methods);
  });
  const p1 = requestStepUp(["password", "totp"]);
  const p2 = requestStepUp(["password"]);
  assert.equal(seen.length, 1, "concurrent callers share one active challenge");
  assert.deepEqual(seen[0], ["password", "totp"]);

  cancelStepUp();
  assert.deepEqual(await Promise.all([p1, p2]), [false, false]);

  // Unmounting the last listener resolves any active challenge with false.
  const p3 = requestStepUp(["totp"]);
  off();
  assert.equal(await p3, false);
});

test("StepUpDialog submits credentials and resolves requestStepUp(true) on 200", async () => {
  const calls: { url: string; body: Record<string, string> }[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), body: JSON.parse(String(init?.body ?? "{}")) as Record<string, string> });
    return new Response(JSON.stringify({ verified_until: "2026-12-28T12:05:00Z", ttl_seconds: 300, mode: "password_and_totp" }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  }) as typeof fetch;

  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><StepUpDialog /></I18nextProvider>);
  const pending = requestStepUp(["password", "totp"]);

  const pwInput = await screen.findByLabelText(locale.settings.stepUp.password);
  const totpInput = await screen.findByLabelText(locale.settings.stepUp.totpCode);
  await user.type(pwInput, "my-secret-pw");
  await user.type(totpInput, "654321");
  await user.click(screen.getByRole("button", { name: locale.settings.stepUp.confirm }));

  assert.equal(await pending, true);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/api/v1/auth/step-up");
  assert.deepEqual(calls[0].body, { password: "my-secret-pw", totp_code: "654321" });
});

test("StepUpDialog shows server error and resolves false on cancel", async () => {
  globalThis.fetch = (async () => new Response(JSON.stringify({ code: "CURRENT_PASSWORD_INVALID", error: "wrong password" }), {
    status: 400,
    headers: { "Content-Type": "application/json" },
  })) as typeof fetch;

  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><StepUpDialog /></I18nextProvider>);
  const pending = requestStepUp(["password"]);

  await user.type(await screen.findByLabelText(locale.settings.stepUp.password), "bad-pw");
  await user.click(screen.getByRole("button", { name: locale.settings.stepUp.confirm }));
  await waitFor(() => assert.ok(screen.getByText(locale.common.apiError.CURRENT_PASSWORD_INVALID)));

  await user.click(screen.getByRole("button", { name: locale.settings.common.cancel }));
  assert.equal(await pending, false);
});

test("fetchWithStepUp and sendFile retry transparently after STEP_UP_REQUIRED", async () => {
  const off = onStepUpChallenge((ch) => {
    if (ch) queueMicrotask(() => ch.resolve(true));
  });
  try {
    let attempts = 0;
    const res = await fetchWithStepUp("/api/v1/mcp/settings", async () => {
      attempts++;
      if (attempts === 1) {
        return new Response(JSON.stringify({ code: "STEP_UP_REQUIRED", params: { methods: ["password"] }, error: "step up" }), {
          status: 403,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ enabled: true }), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    assert.equal(res.status, 200);
    assert.equal(attempts, 2);

    let uploadAttempts = 0;
    globalThis.fetch = (async () => {
      uploadAttempts++;
      if (uploadAttempts === 1) {
        return new Response(JSON.stringify({ code: "STEP_UP_REQUIRED", params: { methods: ["password"] }, error: "step up" }), {
          status: 403,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ status: "started" }), { status: 200, headers: { "Content-Type": "application/json" } });
    }) as typeof fetch;
    const file = new File(["archive-bytes"], "gpuworks.tar.gz", { type: "application/gzip" });
    const out = await sendFile<{ status: string }>("/api/v1/updates/server/upload", file);
    assert.deepEqual(out, { status: "started" });
    assert.equal(uploadAttempts, 2);
  } finally {
    off();
  }
});
