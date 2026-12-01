import { screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { previewMock, resetPreviewMock } from "../src/mocks/handlers/preview";
import { failRoute, hangRoute, renderRoute, spyRequests } from "./utils";

beforeEach(() => resetPreviewMock(1));

/** The preview drawer (its dialog carries aria-label; antd's aria-labelledby ids collide under jsdom). */
const findDrawer = (name: string) =>
  waitFor(() => {
    const el = document.querySelector<HTMLElement>(`[role="dialog"][aria-label="${name}"]`);
    expect(el).not.toBeNull();
    return el!;
  });

async function openBuiltinPreview(name: string) {
  const r = renderRoute("/datasets?tab=builtin");
  await r.user.click(await screen.findByRole("button", { name: `看看 ${name} 的题目` }));
  const drawer = await findDrawer(`题目预览：${name}`);
  return { ...r, drawer };
}

describe("question preview", () => {
  it("renders, then pages, filters, searches and shuffles the questions sent to the model", async () => {
    resetPreviewMock(2);
    const calls = spyRequests("post", "/preview");
    const { user, drawer } = await openBuiltinPreview("GSM8K");
    // rendering first (progress), then the questions
    expect(await within(drawer).findByRole("status", { name: "正在准备题目" })).toBeInTheDocument();
    const cards = await within(drawer).findAllByTestId("preview-sample");
    expect(cards).toHaveLength(10);
    expect(calls[0].body).toMatchObject({
      spec: { benchmarks: [{ ref: "builtin:gsm8k", args: {} }], model: null },
      download: false,
    });
    expect(within(drawer).getByText("1 个基准 · 共 1,319 题 · 每子集上限 不限")).toBeInTheDocument();
    expect(within(drawer).getByText("共 1319 题")).toBeInTheDocument();
    // the first card: the user message as EvalScope renders it (few-shot + question) and the reference answer
    const first = cards[0];
    expect(within(first).getByText("#1")).toBeInTheDocument();
    expect(within(first).getByLabelText("第 1 条消息（user）")).toHaveTextContent(
      /Natalia sold clips to 7 of her friends/,
    );
    expect(within(first).getByText("11")).toBeInTheDocument(); // reference answer
    // paging: only the current page is requested
    await user.click(within(drawer).getByTitle("2"));
    await waitFor(() => expect(within(drawer).getAllByTestId("preview-sample")[0]).toHaveTextContent("#11"));
    // search narrows the set (debounced)
    await user.type(within(drawer).getByRole("searchbox", { name: "搜索题目内容" }), "to 8 of{Enter}");
    await waitFor(() => expect(within(drawer).getByText("共 1 题")).toBeInTheDocument());
    await user.clear(within(drawer).getByRole("searchbox", { name: "搜索题目内容" }));
    // random sample with a reshuffle
    await user.click(within(drawer).getByText("随机抽样"));
    expect(await within(drawer).findByRole("button", { name: /换一批/ })).toBeInTheDocument();
    await waitFor(() => expect(within(drawer).getAllByTestId("preview-sample")[0]).not.toHaveTextContent(/#1(?!\d)/));
  });

  it("shows choices and subsets of a multiple-choice set, after downloading an uncached dataset", async () => {
    const calls = spyRequests("post", "/preview");
    const { user, drawer } = await openBuiltinPreview("ARC");
    const alert = await within(drawer).findByText("数据集尚未缓存：ARC");
    expect(within(drawer).queryByTestId("preview-sample")).not.toBeInTheDocument();
    await user.click(within(alert.closest(".ant-alert") as HTMLElement).getByRole("button", { name: "下载并预览" }));
    await waitFor(() => expect(calls.map((c) => (c.body as { download: boolean }).download)).toEqual([false, true]));
    const cards = await within(drawer).findAllByTestId("preview-sample");
    expect(within(cards[0]).getByText("选项")).toBeInTheDocument();
    expect(within(cards[0]).getByText("Plants")).toBeInTheDocument();
    expect(within(cards[0]).getByText("A")).toBeInTheDocument(); // reference letter
    await user.click(within(drawer).getByRole("combobox", { name: "子集" }));
    await user.click(await screen.findByTitle("ARC-Challenge"));
    await waitFor(() =>
      within(drawer)
        .getAllByTestId("preview-sample")
        .forEach((c) => expect(c).toHaveTextContent("ARC-Challenge")),
    );
  });

  it("explains how to import a dataset when offline", async () => {
    db.info.features.datasets_offline = "always";
    const { user, drawer } = await openBuiltinPreview("ARC");
    await user.click(await within(drawer).findByRole("button", { name: "下载并预览" }));
    expect(await within(drawer).findByText("当前离线，无法下载数据集")).toBeInTheDocument();
    expect(
      within(drawer).getByText("modelscope download --dataset allenai/ai2_arc --cache_dir ./cache"),
    ).toBeInTheDocument();
    expect(within(drawer).getByRole("link", { name: /导入缓存包/ })).toHaveAttribute("href", "/datasets?tab=builtin");
  });

  it("measures input lengths with the model's tokenizer: percentiles, histogram, over-context warning", async () => {
    const lengths = spyRequests("post", "/preview/:id/lengths");
    const { user, drawer } = await openBuiltinPreview("GSM8K");
    await within(drawer).findAllByTestId("preview-sample");
    await user.click(within(drawer).getByRole("tab", { name: "输入长度分布" }));
    // the benchmark preview has no model: the first platform model's server tokenizes
    expect(await within(drawer).findByText("模型服务 Qwen/Qwen3-0.6B-3a8f · 精确")).toBeInTheDocument();
    expect(lengths[0].body).toEqual({
      mode: "auto",
      model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
      refresh: false,
    });
    const stats = within(drawer).getByRole("group", { name: "长度统计" });
    expect(within(stats).getByText("1,319")).toBeInTheDocument();
    expect(within(stats).getByText("P50")).toBeInTheDocument();
    expect(within(drawer).getByRole("img", { name: "输入 token 数分布" })).toHaveAttribute("data-chart", "bar");
    expect(within(drawer).getByText("上下文 4,096 token（来自模型服务）")).toBeInTheDocument();
    expect(within(drawer).getByText("约 7 题的输入超过模型上下文（4,096 token），评测时会报错")).toBeInTheDocument();
    // a user context length recomputes without recounting
    await user.type(within(drawer).getByRole("spinbutton", { name: "模型上下文长度" }), "100000");
    await waitFor(() => expect(within(drawer).queryByText(/超过模型上下文/)).not.toBeInTheDocument());
    expect(within(drawer).getByText("上下文 100,000 token（手动填写）")).toBeInTheDocument();
    expect(lengths).toHaveLength(1);
    // "show the longest" switches to the questions, longest first, with token counts
    await user.click(within(drawer).getByRole("button", { name: "查看最长的题目" }));
    const cards = await within(drawer).findAllByTestId("preview-sample");
    await waitFor(() => expect(within(cards[0]).getByText(/token$/)).toBeInTheDocument());
  });

  it("falls back to an estimate and says so; an explicit unavailable tokenizer fails", async () => {
    const { user, drawer } = await openBuiltinPreview("IFEval");
    await within(drawer).findAllByTestId("preview-sample");
    await user.click(within(drawer).getByRole("tab", { name: "输入长度分布" }));
    await within(drawer).findByText(/模型服务 Qwen/);
    await user.click(within(drawer).getByRole("combobox", { name: "分词器" }));
    await user.click(await screen.findByTitle("按字符估算"));
    await user.click(within(drawer).getByRole("button", { name: "按此设置重新统计" }));
    expect(
      await within(drawer).findByText("没有可用的分词器，token 数为按字符数的估算值，仅供参考"),
    ).toBeInTheDocument();
    expect(within(drawer).getByText("估算")).toBeInTheDocument();

    await user.click(within(drawer).getByRole("combobox", { name: "分词器" }));
    await user.click(await screen.findByTitle("本地分词器"));
    await user.click(within(drawer).getByRole("button", { name: "按此设置重新统计" }));
    expect(await within(drawer).findByText("所选分词器不可用")).toBeInTheDocument();
  });

  it("can cancel a running count", async () => {
    resetPreviewMock(0);
    const { user, drawer } = await openBuiltinPreview("IFEval");
    await within(drawer).findAllByTestId("preview-sample");
    previewMock.polls = 100;
    await user.click(within(drawer).getByRole("tab", { name: "输入长度分布" }));
    const progress = await within(drawer).findByRole("status", { name: "正在统计 token" });
    await user.click(within(progress).getByRole("button", { name: "取消" }));
    expect(await within(drawer).findByText("统计已取消")).toBeInTheDocument();
  });

  it("shows loading and error states", async () => {
    hangRoute("post", "/preview");
    const first = await openBuiltinPreview("GSM8K");
    expect(within(first.drawer).getByRole("status", { name: "加载中" })).toBeInTheDocument();
    first.unmount();
    failRoute("post", "/preview", 400, "preview.invalid_source", {}, "unknown benchmark");
    const second = await openBuiltinPreview("GSM8K");
    expect(await within(second.drawer).findByText("无法预览：unknown benchmark")).toBeInTheDocument();
  });

  it("previews a custom benchmark from its card", async () => {
    resetPreviewMock(0);
    const { user } = renderRoute("/datasets");
    await user.click(await screen.findByRole("button", { name: "看看 faq 的题目" }));
    const drawer = await findDrawer("题目预览：客服 FAQ");
    const cards = await within(drawer).findAllByTestId("preview-sample");
    expect(cards).toHaveLength(3);
    expect(within(cards[0]).getByLabelText("第 1 条消息（system）")).toHaveTextContent("You are a helpful FAQ bot.");
    expect(within(cards[0]).getByLabelText("第 2 条消息（user）")).toHaveTextContent(
      "请简要回答：What is the capital of France?",
    );
    expect(within(drawer).getByText("共 3 题")).toBeInTheDocument();
  });
});

describe("question preview in the wizard", () => {
  it("opens a suite's questions from its card without selecting it", async () => {
    resetPreviewMock(0);
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-8B-1c2d");
    const card = await screen.findByRole("radio", { name: /中文能力/ });
    await user.click(within(card).getByRole("button", { name: "看看 中文能力 的题目" }));
    const drawer = await findDrawer("题目预览：中文能力");
    await within(drawer).findAllByTestId("preview-sample");
    await user.click(within(drawer).getAllByTestId("preview-sample")[0]);
    expect(card).toHaveAttribute("aria-checked", "false");
  });

  it("lists the questions of benchmarks that finish rendering after the first one", async () => {
    resetPreviewMock(2);
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-8B-1c2d");
    const card = await screen.findByRole("radio", { name: /中文能力/ });
    await user.click(within(card).getByRole("button", { name: "看看 中文能力 的题目" }));
    const drawer = await findDrawer("题目预览：中文能力");
    // the first benchmark is listed while the others still render
    expect(await within(drawer).findByText(/^共 \d+ 题$/)).toBeInTheDocument();
    expect(within(drawer).getByRole("tab", { name: "输入长度分布" })).toHaveAttribute("aria-disabled", "true");
    // once every benchmark is ready the list covers all of them, not the first one only
    await waitFor(
      () =>
        expect(within(drawer).getByRole("tab", { name: "输入长度分布" })).not.toHaveAttribute("aria-disabled", "true"),
      { timeout: 8000 },
    );
    const total = within(drawer)
      .getByText(/2 个基准 · 共 [\d,]+ 题/)
      .textContent!.match(/共 ([\d,]+) 题/)![1];
    await waitFor(() => expect(within(drawer).getByText(`共 ${total.replace(/,/g, "")} 题`)).toBeInTheDocument());
    expect(within(drawer).getByRole("combobox", { name: "基准" })).toBeInTheDocument();
  });

  it("summarises the task's input lengths on the confirm step and warns about over-long questions", async () => {
    const calls = spyRequests("post", "/preview");
    const { user } = renderRoute("/new?model=Qwen%2FQwen3-0.6B-3a8f&suite=quick-checkup");
    const card = (await screen.findByText("本任务将使用的题目")).closest(".ant-card") as HTMLElement;
    // arc is not cached: the summary says so and offers the download
    await within(card).findByText("数据集尚未缓存：ARC，下载后才能预览和统计长度");
    await user.click(within(card).getByRole("button", { name: "下载并预览" }));
    const summary = await within(card).findByTestId("length-summary", {}, { timeout: 15000 });
    expect(summary).toHaveTextContent(/^共 150 题 · 输入长度 P50 \d+ \/ P90 \d+ \/ 最大 [\d,]+ token$/);
    expect(within(card).getByText("模型服务 Qwen/Qwen3-0.6B-3a8f · 精确")).toBeInTheDocument();
    expect(within(card).getByText("约 1 题的输入超过模型上下文（4,096 token），评测时会报错")).toBeInTheDocument();
    // the spec sent is the wizard's (model, limit, thinking off) so lengths match the run
    expect(calls[0].body).toMatchObject({
      spec: {
        model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
        params: { limit: 50, disable_thinking: true },
        benchmarks: [{ ref: "builtin:gsm8k" }, { ref: "builtin:arc" }, { ref: "builtin:ifeval" }],
      },
    });
  });
});
