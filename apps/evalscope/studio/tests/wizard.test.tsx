import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { failRoute, hangRoute, renderRoute, spyRequests } from "./utils";

describe("new evaluation wizard", () => {
  it("runs the beginner path: model → suite → confirm → start, with literal request body", async () => {
    const calls = spyRequests("post", "/tasks");
    const { user, router } = renderRoute("/new");
    // step 1: two platform models, nothing preselected
    const radio = await screen.findByRole("radio", { name: "Qwen/Qwen3-0.6B-3a8f" });
    expect(screen.getByRole("button", { name: "下一步" })).toBeDisabled();
    await user.click(radio);
    await user.click(screen.getByRole("button", { name: "下一步" }));
    // step 2: suites; the code suite is disabled with its reason
    const code = await screen.findByRole("radio", { name: /代码/ });
    expect(code).toHaveAttribute("aria-disabled", "true");
    expect(within(code).getByText(/不可用：需要代码沙箱/)).toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: /快速体检/ }));
    expect(screen.getByRole("radio", { name: /快速体检/ })).toHaveAttribute("aria-checked", "true");
    await user.click(screen.getByRole("button", { name: "下一步" }));
    // step 3: compile estimate, thinking off by default with explanation; the hub answers, so the
    // uncached arc is downloaded at run time (no offline issue)
    expect(await screen.findByTestId("estimate")).toHaveTextContent("150 题 · 150 次模型请求");
    expect(screen.getByRole("switch", { name: "关闭思考" })).toBeChecked();
    expect(screen.getByText(/改变评测口径/)).toBeInTheDocument();
    expect(screen.queryByText(/以下数据集未缓存且当前无法联网/)).not.toBeInTheDocument();
    expect(screen.getByLabelText("任务名称")).toHaveValue("Qwen3-0.6B-3a8f 快速体检");
    await user.click(screen.getByRole("button", { name: "开始评测" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    const body = calls[0].body as { spec: Record<string, unknown>; start: boolean; api_keys: object };
    expect(body.start).toBe(true);
    expect(body.api_keys).toEqual({});
    expect(body.spec).toMatchObject({
      name: "Qwen3-0.6B-3a8f 快速体检",
      model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
      suite_id: "builtin:quick-checkup",
      benchmarks: [
        { ref: "builtin:gsm8k", args: { subset_list: ["main"] } },
        { ref: "builtin:arc", args: { subset_list: ["ARC-Challenge"] } },
        { ref: "builtin:ifeval", args: {} },
      ],
      params: { limit: 50, eval_batch_size: 8, timeout: 1800, max_tokens: 8192, disable_thinking: true },
      scoring: { judge: null, per_benchmark: {} },
      task_config_overrides: {},
    });
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/tasks\/st-/));
  });

  it("is keyboard driven: Enter advances, Space picks a suite card", async () => {
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-8B-1c2d");
    // ?model= preselects the platform model and jumps to step 2
    const card = await screen.findByRole("radio", { name: /中文能力/ });
    card.focus();
    await user.keyboard(" ");
    expect(card).toHaveAttribute("aria-checked", "true");
    await user.keyboard("{Enter}");
    expect(await screen.findByLabelText("任务名称")).toHaveValue("Qwen3-8B-1c2d 中文能力");
  });

  it("preselects the only platform model even when external endpoints list models", async () => {
    db.platformModels = ["Qwen/Qwen3-0.6B-3a8f"];
    db.endpoints[0].models_cache = { models: ["gpt-4o-mini"], fetched_at: null, error: null };
    renderRoute("/new");
    expect(await screen.findByRole("radio", { name: "gpt-4o-mini" })).not.toBeChecked();
    await waitFor(() => expect(screen.getByRole("radio", { name: "Qwen/Qwen3-0.6B-3a8f" })).toBeChecked());
    expect(screen.getByRole("button", { name: "下一步" })).toBeEnabled();
  });

  it("asks for the key of a per-run endpoint before starting", async () => {
    db.endpoints[1].models_cache = { models: ["deepseek-chat"], fetched_at: null, error: null };
    db.endpoints[1].key_mode = "per_run";
    const calls = spyRequests("post", "/tasks");
    const { user } = renderRoute("/new?suite=quick-checkup");
    await user.click(await screen.findByRole("radio", { name: "deepseek-chat" }));
    await user.click(screen.getByRole("button", { name: "下一步" }));
    await user.click(await screen.findByRole("button", { name: "下一步" }));
    await screen.findByTestId("estimate");
    await user.click(screen.getByRole("button", { name: "开始评测" }));
    const dialog = await screen.findByRole("dialog", { name: "需要 API Key" });
    await user.click(within(dialog).getByRole("button", { name: "继续" }));
    expect(await within(dialog).findByText("请输入 API Key")).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("DeepSeek 的 API Key"), "sk-x{Enter}");
    await waitFor(() => expect(calls).toHaveLength(1));
    expect((calls[0].body as { api_keys: object }).api_keys).toEqual({ ep_9d3f0w2k5p: "sk-x" });
  });

  it("names the model of a per-run endpoint that lists none, through the access-route picker", async () => {
    db.endpoints[1].models_cache = { models: [], fetched_at: null, error: null };
    db.endpoints[1].key_mode = "per_run";
    const calls = spyRequests("post", "/tasks");
    const { user } = renderRoute("/new?suite=quick-checkup");
    await screen.findByText("手动输入");
    await user.click(screen.getByRole("combobox", { name: "访问方式" }));
    await user.click(await screen.findByTitle("DeepSeek"));
    await user.type(screen.getByLabelText("模型名"), "deepseek-chat{Enter}");
    expect(screen.getByRole("radio", { name: "deepseek-chat · DeepSeek" })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "下一步" }));
    await user.click(await screen.findByRole("button", { name: "下一步" }));
    await screen.findByTestId("estimate");
    await user.click(screen.getByRole("button", { name: "开始评测" }));
    const dialog = await screen.findByRole("dialog", { name: "需要 API Key" });
    await user.type(within(dialog).getByLabelText("DeepSeek 的 API Key"), "sk-y{Enter}");
    await waitFor(() => expect(calls).toHaveLength(1));
    const body = calls[0].body as { spec: { model: unknown }; api_keys: object };
    expect(body.spec.model).toEqual({ source: "endpoint", endpoint_id: "ep_9d3f0w2k5p", model: "deepseek-chat" });
    expect(body.api_keys).toEqual({ ep_9d3f0w2k5p: "sk-y" });
  });

  it("supports ?benchmark=custom:faq (my datasets) and saving as a draft", async () => {
    const calls = spyRequests("post", "/tasks");
    const { user, router } = renderRoute("/new?model=Qwen%2FQwen3-0.6B-3a8f&benchmark=custom:faq");
    expect(await screen.findByTestId("estimate")).toHaveTextContent("3 题");
    await user.click(screen.getByRole("button", { name: "保存为草稿" }));
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/templates\/tp_/));
    expect(calls[0].body).toMatchObject({
      start: false,
      spec: { suite_id: "builtin:my-datasets", benchmarks: [{ ref: "custom:faq" }] },
    });
  });

  it("counts the picked custom benchmarks on the my-datasets card", async () => {
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-0.6B-3a8f&benchmark=custom:faq");
    await screen.findByTestId("estimate");
    await user.click(screen.getByRole("button", { name: "上一步" }));
    const card = await screen.findByRole("radio", { name: /我的数据集/ });
    expect(card).toHaveAttribute("aria-checked", "true");
    expect(within(card).getByText("约 3 题")).toBeInTheDocument();
  });

  it("shows server-side validation errors from POST /tasks", async () => {
    failRoute("post", "/tasks", 400, "task.invalid_spec");
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-0.6B-3a8f&suite=quick-checkup");
    await screen.findByTestId("estimate");
    await user.click(screen.getByRole("button", { name: "开始评测" }));
    expect(await screen.findByText("配置校验未通过")).toBeInTheDocument();
  });

  it("lets the user type a model when the model list fails, and opens advanced settings", async () => {
    failRoute("get", "/models", 502, "studio.internal");
    const { user } = renderRoute("/new");
    expect(await screen.findByText("模型列表加载失败，可以在下方手动输入模型名")).toBeInTheDocument();
    await user.type(screen.getByLabelText("模型名"), "my-model{Enter}");
    expect(screen.getByRole("radio", { name: "my-model" })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "下一步" }));
    await user.click(await screen.findByRole("radio", { name: /数学推理/ }));
    await user.click(screen.getByRole("button", { name: "下一步" }));
    await user.click(await screen.findByText("高级设置"));
    const drawer = (await screen.findByText("运行参数")).closest(".ant-drawer") as HTMLElement;
    const limit = within(drawer).getByLabelText(/每子集题量上限/);
    expect(limit).toHaveValue("100");
    await user.click(limit);
    // rc-drawer closes on keyCode (user-event does not set it)
    fireEvent.keyDown(limit, { key: "Escape", keyCode: 27 });
    await waitFor(() => expect(document.querySelector(".ant-drawer-open")).toBeNull());
  });

  async function toConfirmStep(user: ReturnType<typeof renderRoute>["user"]) {
    await user.click(await screen.findByRole("radio", { name: "Qwen/Qwen3-0.6B-3a8f" }));
    await user.click(screen.getByRole("button", { name: "下一步" }));
    await user.click(await screen.findByRole("radio", { name: /快速体检/ }));
    await user.click(screen.getByRole("button", { name: "下一步" }));
    await screen.findByRole("switch", { name: "关闭思考" });
  }

  it("says the estimate is being calculated until /compile answers, not '—'", async () => {
    hangRoute("post", "/compile");
    const { user } = renderRoute("/new");
    await toConfirmStep(user);
    const cell = screen.getByText("预计").closest("tr") as HTMLElement;
    // right away (inside the debounce, before the request) and while the request is pending
    expect(within(cell).getByRole("status")).toHaveTextContent("计算中…");
    await act(() => new Promise((r) => setTimeout(r, 600)));
    expect(within(cell).getByRole("status")).toHaveTextContent("计算中…");
    expect(within(cell).queryByText("—")).toBeNull();
  });

  it("offline: missing datasets block the start and offer this image's preparation command", async () => {
    db.hubReachable = false;
    const { user } = renderRoute("/new");
    await toConfirmStep(user);
    const alert = (await screen.findByText("以下数据集未缓存且当前无法联网：arc")).closest(".ant-alert") as HTMLElement;
    const command =
      'docker run --rm -v "$PWD:/out" gpuworks/evalscope:1.14.0-r5 evalscope-studio prepare-offline arc -o /out/evalscope-datasets.tar.gz';
    expect(within(alert).getByTestId("offline-command")).toHaveTextContent(command);
    expect(within(alert).getByText(/能访问 ModelScope、装有 Docker 的机器上/)).toBeInTheDocument();
    expect(within(alert).getByText(/内置基准与缓存 → 数据集缓存 → 导入缓存/)).toBeInTheDocument();
    await user.click(within(alert).getByRole("button", { name: "复制离线准备命令" }));
    expect(await navigator.clipboard.readText()).toBe(command);
    // the issue is not repeated in the generic error list, and the task cannot start
    expect(screen.queryByText("配置还有问题，修正后才能开始")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "开始评测" })).toBeDisabled();
  });

  it("offline: suites disabled for uncached datasets explain how to prepare them", async () => {
    db.suites[0] = { ...db.suites[0], available: false, unavailable_reason: "dataset_offline" };
    db.info.offline.image = null; // image unknown: the published name of this version and revision
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-8B-1c2d");
    const quick = await screen.findByRole("radio", { name: /快速体检/ });
    expect(quick).toHaveAttribute("aria-disabled", "true");
    expect(within(quick).getByText("不可用：数据集未缓存且当前无法联网")).toBeInTheDocument();
    const alert = screen.getByText(/快速体检：数据集未缓存且当前无法联网/).closest(".ant-alert") as HTMLElement;
    // gsm8k and ifeval are cached; only arc is missing
    await waitFor(() =>
      expect(within(alert).getByTestId("offline-command")).toHaveTextContent(
        'docker run --rm -v "$PWD:/out" gpuworks/evalscope:1.14.0-r5 evalscope-studio prepare-offline arc -o /out/evalscope-datasets.tar.gz',
      ),
    );
    await user.click(quick);
    expect(quick).toHaveAttribute("aria-checked", "false");
  });

  it("shows '—' for the estimate when /compile fails", async () => {
    failRoute("post", "/compile", 500, "studio.internal");
    const { user } = renderRoute("/new");
    await toConfirmStep(user);
    const cell = screen.getByText("预计").closest("tr") as HTMLElement;
    await waitFor(() => expect(within(cell).getByText("—")).toBeInTheDocument());
    expect(within(cell).queryByRole("status")).toBeNull();
  });
});
