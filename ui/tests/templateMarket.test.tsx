import { createI18n } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";

const { MemoryRouter } = await import("react-router-dom");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: TemplateMarket } = await import("../src/pages/inferenceTemplates/TemplateMarket.tsx");
const { i18n } = await createI18n(["inferenceTemplates"]);
beforeEach(t => {
  t.mock.method(api, "detectedInferenceTemplateChips", async () => ({ items: [{ vendor: "nvidia", name: "NVIDIA H20", display_name: "H20" }] }));
  t.mock.method(api, "inferenceTemplateChips", async () => ({ items: [] }));
});
afterEach(cleanup);

const pending = { state: "unknown", code: "REQUIREMENT_UNKNOWN" };
const plan = {
  hub: "flitai", plan_id: "P1", release_id: "R12", model_key: "qwen/8b", spec_name: "fp8-default-vllm-h20", title_en: "H20",
  source: "community", publisher_id: "author-a", version: "v1", manifest_sha: "abc", file_sha: "def",
  engine: "vllm", quantization: "BF16", gpu_match: pending, install_state: "not_imported",
};
const other = { ...plan, publisher_id: "author-b", plan_id: "P2", release_id: "R20", install_state: "imported" };
const first = { page: 1, total: 21, items: [plan], engines: ["sglang", "vllm"], index_revision: 9, next_cursor: "next", last_cursor: "next", last_verified_at: null, expired: false };
const details = { ...other, index_revision: 9, title_zh: "方案", title_en: "Plan", recommended: false, args: [], files: [], risks: [], diff: [], gpus: { vendor: "NVIDIA" }, local: null, display: { gpu_count: 2, min_vram_gb: 96 }, checks: {
  card_count: pending, vram: pending, image: { state: "mismatch", code: "IMAGE_MISSING" },
  weights: pending, placement: { state: "mismatch", code: "COMMUNITY_RESOURCES_SPLIT" },
  deployment_permission: { state: "mismatch", code: "DEPLOYMENT_FORBIDDEN" },
} };

function mount(query = "", compact = false) {
  render(<I18nextProvider i18n={i18n}>
    <MemoryRouter initialEntries={["/inference-templates?view=market" + query]}>
      <TemplateMarket compact={compact} addingChip={false} setAddingChip={() => {}} />
    </MemoryRouter>
  </I18nextProvider>);
  return userEvent.setup();
}

test("market composes filters and binds each cursor to the local search without reading details", async t => {
  const paths: string[] = [];
  t.mock.method(globalThis, "fetch", async (url: string) => {
    paths.push(String(url));
    return Response.json(url.includes("cursor=next") ? { ...first, page: 2, items: [other], next_cursor: null } : first);
  });
  const user = mount();
  await screen.findByText("author-a");
  const title = within(screen.getByRole("table")).getByRole("button", { name: "H20" });
  assert.ok(title.closest('[data-slot="data-table"]'));
  assert.ok(screen.getByText("qwen/8b"));
  assert.equal(screen.queryByText(plan.spec_name), null);
  assert.ok(screen.getByText("Page 1 of 2").closest('[data-slot="data-table-pagination"]'));
  assert.equal(title.closest("td")?.querySelector("img")?.getAttribute("src"), "/model-org-icons/qwen.webp");
  assert.deepEqual(paths, ["/api/v1/community/plans?limit=20"]);
  const search = screen.getByRole("textbox", { name: "Search models, plans or GPUs" });
  assert.match(search.getAttribute("placeholder")!, /qwen 5090/);
  const source = screen.getByRole("group", { name: "Plan source" });
  const toolbar = source.closest(".resource-table-toolbar-left");
  assert.ok(toolbar?.contains(screen.getByRole("checkbox")) && toolbar.contains(search));
  assert.equal(screen.queryByText("Plans (21)"), null);
  assert.ok(screen.getByText(/Catalog last verified/).closest(".resource-table-toolbar-right"));
  assert.equal(screen.getByRole("button", { name: "Filters" }).getAttribute("aria-expanded"), "true");
  assert.equal(screen.getAllByRole("textbox").length, 1);
  for (const name of ["vLLM", "SGLang"]) {
    const logo = screen.getByRole("button", { name }).querySelector("img");
    assert.equal(logo?.getAttribute("src"), `/assets/engine-logos/${name.toLowerCase()}.svg`);
    assert.equal(logo?.alt, "");
  }
  await user.click(screen.getByRole("button", { name: "vLLM" }));
  await screen.findByText("author-a");
  await user.click(within(screen.getByRole("group", { name: /NVIDIA/i })).getByRole("button", { name: "H20" }));
  await screen.findByText("author-a");
  await user.type(search, "qwen 5090");
  await user.click(screen.getByRole("checkbox"));
  await screen.findByText("author-a");
  const path = "/api/v1/community/plans?q=qwen+5090&engine=vllm&gpu=NVIDIA+H20&compatible_only=true&limit=20";
  assert.equal(paths.at(-1), path);
  await user.click(screen.getByRole("button", { name: "Next page" }));
  await screen.findByText("author-b");
  assert.equal(paths.at(-1), path + "&cursor=next&index_revision=9");
  await user.click(screen.getByRole("button", { name: "Previous page" }));
  await screen.findByText("author-a");
  assert.equal(paths.at(-1), path);
  await user.click(screen.getByRole("checkbox"));
  await screen.findByText("author-a");
  assert.equal(paths.at(-1), path.replace("&compatible_only=true", ""));
  assert.equal(paths.length, 7);
  await user.click(screen.getByRole("button", { name: "Clear filters" }));
  await screen.findByText("author-a");
  assert.equal(paths.at(-1), "/api/v1/community/plans?q=qwen+5090&limit=20");
});

test("market provider selection includes other pages, resets the cursor and keeps search and source", async t => {
  const requests: URLSearchParams[] = [];
  t.mock.method(globalThis, "fetch", async (url: string) => {
    requests.push(new URL(url, "http://localhost").searchParams);
    return Response.json({ ...first, provider_counts: { "deepseek-ai": 1, qwen: 20 } });
  });
  const user = mount("&q=chat&source=official&provider=Qwen&cursor=next&index_revision=9");
  await screen.findByText("author-a");
  assert.deepEqual(requests[0].getAll("provider"), ["qwen"]);
  assert.equal(requests[0].get("cursor"), "next");
  const providers = within(screen.getByRole("group", { name: "Model provider" }));
  assert.equal(providers.getByRole("button", { name: /^Qwen20$/ }).getAttribute("aria-pressed"), "true");
  providers.getByRole("button", { name: /^DeepSeek1$/ }).focus();
  await user.keyboard("{Enter}{Escape}");
  await waitFor(() => assert.deepEqual(requests.at(-1)?.getAll("provider"), ["qwen", "deepseek-ai"]));
  const query = requests.at(-1)!;
  assert.ok(!query.has("cursor") && !query.has("index_revision"));
  assert.equal(query.get("source"), "official");
  assert.equal(query.get("q"), "chat");
  await user.click(await screen.findByRole("button", { name: "Next page" }));
  await waitFor(() => assert.equal(requests.at(-1)?.get("cursor"), "next"));
  assert.deepEqual(requests.at(-1)?.getAll("provider"), ["qwen", "deepseek-ai"]);
  await user.click(screen.getByRole("button", { name: "Clear filters" }));
  await waitFor(() => assert.equal(requests.at(-1)?.has("provider"), false));
  assert.equal(requests.at(-1)?.get("q"), "chat");
});

test("market chip vendors and watched models share a row, a cursor reset and a single All action", async t => {
  const paths: URLSearchParams[] = [];
  t.mock.method(globalThis, "fetch", async (url: string) => {
    paths.push(new URL(url, "http://localhost").searchParams);
    return Response.json({ ...first, provider_counts: { qwen: 20 }, gpu_vendor_counts: { nvidia: 11, ascend: 9, amd: 0 } });
  });
  const user = mount("&cursor=next&index_revision=9&gpu_vendor=Ascend");
  await screen.findByText("author-a");
  const brands = within(screen.getByRole("group", { name: "Chip vendor" }));
  assert.equal(brands.getByRole("button", { name: /Ascend/i }).getAttribute("aria-pressed"), "true");
  assert.equal(brands.queryByRole("button", { name: /AMD/i }), null);
  const chip = within(screen.getByRole("group", { name: /NVIDIA/i })).getByRole("button", { name: "H20" });
  await user.click(chip);
  await waitFor(() => assert.equal(paths.at(-1)?.get("gpu"), "NVIDIA H20"));
  assert.deepEqual(paths.at(-1)?.getAll("gpu_vendor"), ["ascend"]);
  assert.equal(paths.at(-1)?.has("cursor"), false);
  await user.click(brands.getByRole("button", { name: /NVIDIA/i }));
  await waitFor(() => assert.deepEqual(paths.at(-1)?.getAll("gpu_vendor"), ["ascend", "nvidia"]));
  await user.click(within(chip.closest("section")!).getByRole("button", { name: "All" }));
  await waitFor(() => assert.equal(paths.at(-1)?.has("gpu_vendor"), false));
  assert.equal(paths.at(-1)?.has("gpu"), false);
});

test("only providers with matching plans are offered and a selected provider stays removable when collapsed", async t => {
  const common = Object.fromEntries(Array.from({ length: 10 }, (_, index) => ["model-" + index, 2]));
  t.mock.method(api.community, "plans", async () => ({
    ...first, provider_counts: { ...common, qwen: 1, "deepseek-ai": 0 },
  }));
  const user = mount();
  await screen.findByText("author-a");
  const providers = within(screen.getByRole("group", { name: "Model provider" }));
  assert.equal(providers.queryByRole("button", { name: /^Qwen/ }), null);
  const more = providers.getByRole("button", { name: "Show 1 more" });
  assert.equal(more.parentElement, providers.getByRole("button", { name: "All" }).parentElement);
  await user.click(more);
  assert.equal(providers.queryByRole("button", { name: /^DeepSeek/ }), null);
  await user.click(providers.getByRole("button", { name: "Qwen1" }));
  const before = providers.getAllByRole("button").map(button => button.textContent);
  await user.click(screen.getByRole("button", { name: "vLLM" }));
  await screen.findByText("author-a");
  assert.deepEqual(providers.getAllByRole("button").map(button => button.textContent), before);
  assert.equal(providers.getByRole("button", { name: "Qwen1" }).getAttribute("aria-pressed"), "true");
  await user.click(providers.getByRole("button", { name: "Qwen1" }));
  assert.equal(providers.getByRole("button", { name: "All" }).getAttribute("aria-pressed"), "true");
});

test("market types hide empty options even after selection and support clearing filters", async t => {
  const paths: URLSearchParams[] = [];
  t.mock.method(globalThis, "fetch", async (url: string) => {
    const params = new URL(url, "http://localhost").searchParams;
    paths.push(params);
    return Response.json({ ...first, operation_counts: params.has("engine") ? { "openai.embeddings": 0 } :
      { "openai.chat": 2, "openai.embeddings": 3, "openai.rerank": 0 } });
  });
  const user = mount("&provider=qwen&cursor=next&index_revision=9");
  await screen.findByText("author-a");
  const types = within(screen.getByRole("group", { name: "Filter by task type" }));
  assert.deepEqual(types.getAllByRole("button").map(b => b.textContent), ["All", "Chat2", "Embeddings3"]);
  assert.equal(paths[0].has("operation"), false);
  await user.click(types.getByRole("button", { name: "Embeddings3" }));
  await user.click(types.getByRole("button", { name: "Chat2" }));
  await waitFor(() => assert.deepEqual(paths.at(-1)?.getAll("operation"), ["openai.embeddings", "openai.chat"]));
  assert.equal(paths.at(-1)?.has("cursor"), false);
  assert.equal(paths.at(-1)?.get("provider"), "qwen");
  await user.click(screen.getByRole("button", { name: "vLLM" }));
  await waitFor(() => assert.deepEqual(types.getAllByRole("button").map(b => b.textContent), ["All", "Chat"]));
  assert.ok(types.getByRole("button", { name: "Chat" }).hasAttribute("disabled"));
  await user.click(screen.getByRole("button", { name: "Clear filters" }));
  await waitFor(() => assert.equal(paths.at(-1)?.has("operation"), false));
});

test("more types expands in the badge row and keeps selected types visible after collapsing", async t => {
  const keys = ["openai.chat", "openai.completions", "openai.embeddings", "openai.rerank", "openai.audio.transcribe",
    "openai.audio.speech", "openai.image.generate", "openai.image.edit"];
  t.mock.method(api.community, "plans", async () => ({ ...first, operation_counts: Object.fromEntries(keys.map(k => [k, 2])) }));
  const user = mount();
  await screen.findByText("author-a");
  const types = within(screen.getByRole("group", { name: "Filter by task type" }));
  assert.equal(types.queryByRole("button", { name: /^Image generation/ }), null);
  await user.click(types.getByRole("button", { name: "Show 2 more types" }));
  await user.click(types.getByRole("button", { name: /^Image generation/ }));
  await user.click(types.getByRole("button", { name: "Show fewer types" }));
  assert.equal(types.getByRole("button", { name: /^Image generation/ }).getAttribute("aria-pressed"), "true");
  assert.ok(types.getByRole("button", { name: "Show 1 more type" }));
});

test("market splits dated release labels without losing the complete version", async t => {
  const version = "nightly-2026-12-27.89e9bc51";
  t.mock.method(api.community, "plans", async () => ({ ...first, items: [{ ...plan, version }, other] }));
  mount();
  const cell = await screen.findByTitle(version);
  assert.ok(within(cell).getByText("nightly"));
  assert.ok(within(cell).getByText("2026-12-27.89e9bc51"));
  assert.equal(screen.getByTitle("v1").textContent, "v1");
});

test("retrying chip discovery preserves the filtered catalog and its search", async t => {
  const plans = t.mock.method(api.community, "plans", async () => first);
  const chips = t.mock.method(api, "inferenceTemplateChips", async () => ({ items: [] }));
  chips.mock.mockImplementationOnce(async () => { throw new Error("offline"); });
  const user = mount("&source=community&q=qwen");
  await screen.findByText("author-a");
  await user.click(await screen.findByRole("button", { name: "Retry loading chips" }));
  const group = await screen.findByRole("group", { name: /NVIDIA/i });
  assert.ok(within(group).getByRole("button", { name: "H20" }));
  assert.equal(screen.queryByText(/Could not load chip models/), null);
  assert.equal((screen.getByRole("textbox") as HTMLInputElement).value, "qwen");
  assert.equal(plans.mock.callCount(), 1);
  assert.deepEqual(plans.mock.calls[0].arguments[0].source, ["community"]);
  assert.equal(chips.mock.callCount(), 2);
});

test("the market DataTable uses server cursors for the last, previous and first pages", async t => {
  const paths: string[] = [];
  t.mock.method(globalThis, "fetch", async (url: string) => {
    paths.push(url);
    const page = url.includes("cursor=end") ? 4 : url.includes("cursor=back") ? 3 : 1;
    return Response.json({ ...first, total: 34, page, last_cursor: "end", previous_cursor: "back" });
  });
  const user = mount("&limit=10&source=official");
  await screen.findByText("Page 1 of 4");
  const base = "/api/v1/community/plans?source=official&limit=10";
  await user.click(screen.getByRole("button", { name: "Last page" }));
  await screen.findByText("Page 4 of 4");
  await user.click(screen.getByRole("button", { name: "Previous page" }));
  await screen.findByText("Page 3 of 4");
  await user.click(screen.getByRole("button", { name: "First page" }));
  await screen.findByText("Page 1 of 4");
  assert.deepEqual(paths, [base, base + "&cursor=end&index_revision=9", base + "&cursor=back&index_revision=9", base]);
});

test("market filters remain selectable on empty results and search does not need a submit button", async t => {
  const plans = t.mock.method(api.community, "plans", async () => ({ ...first, items: [], total: 0, next_cursor: null }));
  const user = mount("&source=official&gpu=H20&engine=sglang");
  const engine = await screen.findByRole("button", { name: "SGLang" });
  assert.equal(engine.getAttribute("aria-pressed"), "true");
  assert.equal(screen.getByRole("button", { name: "H20" }).getAttribute("aria-pressed"), "true");
  await user.click(screen.getByRole("button", { name: "Community" }));
  await user.type(screen.getByRole("textbox"), "qwen");
  await waitFor(() => assert.equal(plans.mock.calls.at(-1)?.arguments[0].q, "qwen"));
  const query = plans.mock.calls.at(-1)?.arguments[0];
  assert.deepEqual(query.source, ["official", "community"]);
  assert.deepEqual(query.engine, ["sglang"]);
  assert.deepEqual(query.gpu, ["H20"]);
  await user.click(screen.getByRole("button", { name: "vLLM" }));
  await waitFor(() => assert.deepEqual(plans.mock.calls.at(-1)?.arguments[0].engine, ["sglang", "vllm"]));
  await user.click(screen.getByRole("button", { name: "Official" }));
  await waitFor(() => assert.deepEqual(plans.mock.calls.at(-1)?.arguments[0].source, ["community"]));
});

test("changed catalog restarts the same filtered search and expired pages disable release reads", async t => {
  const plans = t.mock.method(api.community, "plans", async (query: { cursor?: string }) => {
    if (query.cursor) throw new APIError("COMMUNITY_CATALOG_CHANGED", undefined, "changed", 409);
    return { ...first, expired: true, next_cursor: null };
  });
  const user = mount("&source=official&q=abc&cursor=a&index_revision=9");
  await screen.findByText(/The catalog changed/);
  assert.ok(await screen.findByText(/Verification has expired/));
  assert.equal(plans.mock.callCount(), 2);
  const retried = plans.mock.calls[1].arguments[0];
  assert.equal(retried.cursor, undefined);
  assert.equal(retried.index_revision, undefined);
  assert.equal(retried.q, "abc");
  assert.deepEqual(retried.source, ["official"]);
  const button = within(screen.getByRole("table")).getByRole("button", { name: "H20" });
  assert.ok(button.hasAttribute("disabled") || button.getAttribute("aria-disabled") === "true");
  await user.click(screen.getByRole("button", { name: "Refresh catalog" }));
  await waitFor(() => assert.equal(plans.mock.callCount(), 3));
});

test("selecting one of two same-name releases checks only that version and never creates an import", async t => {
  const paths: string[] = [];
  const relatedIndex = "/api/v1/inference-templates/index?related_to=qwen%2F8b";
  t.mock.method(api.community, "copies", async () => ({items:[], total:0}));
  t.mock.method(globalThis, "fetch", async (url: string, init?: RequestInit) => {
    if (url === relatedIndex) {
      paths.push(`${init?.method ?? "GET"} ${url}`);
      return Response.json({ items: [], model_key: other.model_key });
    }
    paths.push(String(url));
    return Response.json(paths.length === 1 ? { ...first, items: [plan, other], next_cursor: null, sync_failed: true } : details);
  });
  const user = mount("", true);
  await screen.findByText(/marketplace is unreachable/);
  await user.click(within(screen.getByRole("table")).getAllByRole("button", { name: "H20" })[1]);
  await user.click(await screen.findByRole("tab", { name: /Compatibility and risks/ }));
  const panel = within(screen.getByRole("tabpanel", { name: /Compatibility and risks/ }));
  const checks = within(panel.getByRole("list", { name: "Cluster compatibility" }));
  const identity = within(panel.getByRole("list", { name: "Basic information" }));
  assert.ok(identity.getByText("R20"));
  assert.ok(await checks.findByText("No access"));
  assert.ok(panel.getByText("Missing"));
  assert.ok(panel.getByText("Resources split"));
  assert.ok(panel.getByText(/96 GB/));
  assert.ok(panel.getByText(/Administrators can still save/));
  assert.deepEqual(paths, [
    "/api/v1/community/plans?limit=20", "/api/v1/community/plans/P2?hub=flitai&release_id=R20", `GET ${relatedIndex}`,
  ]);
});

test("the marketplace detail page aborts a closed request and rejects cross-version display on retry", async t => {
  t.mock.method(api.community, "plans", async () => ({ ...first, items: [plan, other] }));
  let signal: AbortSignal | undefined;
  let wrongRelease = true;
  const reads = t.mock.method(api.community, "detail", async (row: typeof plan, request: AbortSignal) => {
    if (row.plan_id === "P1") {
      signal = request;
      return new Promise(resolve => request.addEventListener("abort", () => resolve({ ...details, ...plan })));
    }
    return wrongRelease ? { ...details, release_id: "other" } : details;
  });
  const user = mount();
  await screen.findByText("author-b");
  await user.click(within(screen.getByRole("table")).getAllByRole("button", { name: "H20" })[0]);
  await screen.findByRole("group", { name: "Record navigation" });
  await user.keyboard("{Escape}");
  await waitFor(() => assert.ok(signal?.aborted));
  await user.click(within(screen.getByRole("table")).getAllByRole("button", { name: "H20" })[1]);
  await screen.findByText("Could not check this release");
  assert.equal(screen.queryByText(/96 GB/), null);
  wrongRelease = false;
  await user.click(screen.getByRole("button", { name: "Retry" }));
  await user.click(await screen.findByRole("tab", { name: /Compatibility and risks/ }));
  await screen.findByText(/96 GB/);
  assert.equal(reads.mock.callCount(), 3);
});

test("crossing a cursor boundary resolves the adjacent release and restores the filtered page", async t => {
  const items = Array.from({ length: 20 }, (_, i) => ({ ...plan, plan_id: "a" + i, title_en: "Plan " + i }));
  const pages = t.mock.method(api.community, "plans", async query => query.cursor
    ? { ...first, page: 2, items: [other], next_cursor: null } : { ...first, items });
  t.mock.method(api.community, "copies", async () => ({ items: [], total: 0 }));
  t.mock.method(api.community, "detail", async release => ({ ...details, ...(release.plan_id === "P2" ? other : items[19]) }));
  const user = mount("&q=H20");
  await user.click(await screen.findByRole("button", { name: "Plan 19" }));
  await user.click(await screen.findByRole("button", { name: "Next record" }));
  await screen.findByRole("heading", { name: "H20" });
  assert.equal(pages.mock.calls[1].arguments[0].cursor, "next");
  assert.equal(pages.mock.calls[1].arguments[0].q, "H20");
  await user.click(screen.getByRole("button", { name: /Back to List/ }));
  await screen.findByRole("table");
  assert.equal(pages.mock.callCount(), 2);
  assert.equal((screen.getByRole("textbox") as HTMLInputElement).value, "H20");
});

test("market runtime renders verified fields in an open group and only links known repositories", async t => {
  t.mock.method(api.community, "plans", async () => first);
  const yaml = `models:
  - model_id: qwen/8b
    specs:
      - name: fp8-default-vllm-h20
        env: {PORT: "8000", EMPTY: ""}
        pre_start_argv: [prepare, "/a b"]
`;
  t.mock.method(api.community, "detail", async () => ({ ...details, ...plan, yaml, image: "demo/image", args: ["--tp-size", "${TP_SIZE}"],
    weights: "modelscope:ZhipuAI/Glyph@123456 | huggingface:org/model@abc | other:unknown/data | huggingface:../invalid" }));
  const user = mount();
  await user.click(await within(await screen.findByRole("table")).findByRole("button", { name: "H20" }));
  await user.click(await screen.findByRole("tab", { name: "Launch Configuration" }));
  const args = await screen.findByLabelText("Launch arguments");
  assert.equal(args.closest("details")?.open, true);
  assert.equal(args.textContent, "--tp-size\n${TP_SIZE}");
  assert.equal(screen.getByLabelText("Environment variables").textContent, "PORT=8000\nEMPTY=");
  assert.equal(screen.getByLabelText("Pre-start command").textContent, "prepare\n/a b");
  assert.equal(screen.getByRole("link", { name: "modelscope:ZhipuAI" }).getAttribute("href"), "https://modelscope.cn/models/ZhipuAI/Glyph");
  assert.equal(screen.getByRole("link", { name: "huggingface:org" }).getAttribute("href"), "https://huggingface.co/org/model");
  assert.equal(screen.getByText("other:unknown/data").closest("a"), null);
  assert.equal(screen.getByText("huggingface:../invalid").closest("a"), null);
});

test("runtime never supplements the selected release with another model's environment", async t => {
  t.mock.method(api.community, "plans", async () => first);
  const yaml = "models: [{model_id: other/8b, specs: [{name: fp8-default-vllm-h20, env: {PORT: '1234'}}]}]";
  t.mock.method(api.community, "detail", async () => ({ ...details, ...plan, yaml, args: ["--port", "8000"] }));
  const user = mount();
  await user.click(await within(await screen.findByRole("table")).findByRole("button", { name: "H20" }));
  await user.click(await screen.findByRole("tab", { name: "Launch Configuration" }));
  assert.equal((await screen.findByLabelText("Launch arguments")).textContent, "--port\n8000");
  assert.equal(screen.getByLabelText("Environment variables").textContent, "—");
});
