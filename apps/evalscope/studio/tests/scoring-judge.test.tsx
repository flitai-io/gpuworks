import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { failRoute, findLoading, hangRoute, renderRoute, spyRequests } from "./utils";

const MINE = "/scoring/judges/jt_4p0x2b7h9s";
const DEFAULT_TEMPLATE =
  "请根据参考答案判断回答是否正确。\n[问题]\n{question}\n[参考答案]\n{gold}\n[回答]\n{pred}\n\n评分标准：\n{scale}";

/** Cheaper than role queries on this large page. */
const runButton = async () => (await screen.findByText("运行试评", { selector: "button span" })).closest("button")!;
const addRowButton = async () => (await screen.findByText("添加样例", { selector: "button span" })).closest("button")!;

const template = () => screen.getByLabelText("提示词模板") as HTMLTextAreaElement;

async function setTemplate(user: ReturnType<typeof renderRoute>["user"], text: string) {
  const box = template();
  await user.clear(box);
  await user.paste(text);
}

describe("JudgeEditor loading and errors", () => {
  it("shows a skeleton while the template loads", async () => {
    hangRoute("get", "/judges/*");
    renderRoute(MINE);
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the not-found error with a way back", async () => {
    failRoute("get", "/judges/*", 404, "studio.not_found", { kind: "judge", id: "jt_nope" });
    renderRoute("/scoring/judges/jt_nope");
    expect(await screen.findByRole("alert")).toHaveTextContent("对象不存在或已被删除");
    expect(screen.getByRole("link", { name: "返回列表" })).toBeInTheDocument();
  });
});

describe("JudgeEditor form", () => {
  it("starts from a usable pattern template", async () => {
    renderRoute("/scoring/judges/new");
    expect(await screen.findByText("新建裁判模板", { selector: "span" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "分档（pattern）" })).toBeChecked();
    expect(template().value).toBe(DEFAULT_TEMPLATE);
    expect(screen.getByLabelText("第 1 档标签")).toHaveValue("A");
    expect(screen.getByLabelText("第 2 档标签")).toHaveValue("B");
    expect(screen.getByLabelText("第 1 档分数")).toHaveValue("1.0");
    expect(screen.getByLabelText("第 2 档说明")).toHaveValue("回答错误");
    expect(screen.getByText(/评测时 \{question\} 是对话的 markdown 文本/)).toBeInTheDocument();
  });

  it("inserts placeholders at the end of the template, also by keyboard", async () => {
    const { user } = renderRoute("/scoring/judges/new");
    await screen.findByLabelText("名称");
    await setTemplate(user, "评分：");
    await user.click(screen.getByRole("button", { name: "插入 {question}" }));
    expect(template().value).toBe("评分：{question}");
    screen.getByRole("button", { name: "插入 {gold}" }).focus();
    await user.keyboard("{Enter}");
    expect(template().value).toBe("评分：{question}{gold}");
  });

  it("flags a template without {pred} as an error and blocks saving", async () => {
    const posts = spyRequests("post", "/judges");
    const { user } = renderRoute("/scoring/judges/new");
    await user.type(await screen.findByLabelText("名称"), "无回答");
    await setTemplate(user, "只有 {question} 和 {gold}");
    const alert = await screen.findByText("提示词模板里必须包含 {pred}，否则裁判看不到模型的回答。");
    expect(alert).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(posts).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "插入 {pred}" }));
    await waitFor(() => expect(screen.queryByText(/必须包含 \{pred\}/)).not.toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(posts).toHaveLength(1));
  });

  it("warns, without blocking, when a reference is required but {gold} is missing", async () => {
    const { user } = renderRoute("/scoring/judges/new");
    await screen.findByLabelText("名称");
    await setTemplate(user, "[问题]{question}\n[回答]{pred}\n{scale}");
    expect(await screen.findByText(/已打开“需要参考答案”，但模板里没有 \{gold\}/)).toBeInTheDocument();
    await user.click(screen.getByRole("switch", { name: "需要参考答案" }));
    await waitFor(() => expect(screen.queryByText(/但模板里没有 \{gold\}/)).not.toBeInTheDocument());
  });

  it("validates the scale: unique labels, 0–1 scores and 2–20 rows", async () => {
    const { user } = renderRoute("/scoring/judges/new");
    const second = await screen.findByLabelText("第 2 档标签");
    await user.clear(second);
    await user.type(second, "A");
    expect(await screen.findAllByText("标签不能重复")).toHaveLength(2);
    await user.clear(second);
    expect(await screen.findByText("标签不能为空")).toBeInTheDocument();
    await user.type(second, "B");

    const score = screen.getByLabelText("第 1 档分数");
    await user.clear(score);
    await user.type(score, "1.5");
    expect(await screen.findByText("分数需在 0 到 1 之间")).toBeInTheDocument();
    await user.clear(score);
    await user.type(score, "0.8");
    await waitFor(() => expect(screen.queryByText("分数需在 0 到 1 之间")).not.toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: "删除第 2 档" }));
    expect(await screen.findByText("刻度需要 2–20 项")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "添加一档" }));
    await waitFor(() => expect(screen.queryByText("刻度需要 2–20 项")).not.toBeInTheDocument());
  });

  it("reorders scale rows", async () => {
    const { user } = renderRoute("/scoring/judges/new");
    await screen.findByLabelText("第 1 档标签");
    expect(screen.getByRole("button", { name: "上移第 1 档" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "下移第 1 档" }));
    expect(screen.getByLabelText("第 1 档标签")).toHaveValue("B");
    expect(screen.getByLabelText("第 2 档标签")).toHaveValue("A");
  });

  it("hides the scale for the numeric type and sends no labels", async () => {
    const posts = spyRequests("post", "/judges");
    const { user } = renderRoute("/scoring/judges/new");
    await user.type(await screen.findByLabelText("名称"), "直接打分");
    await user.click(screen.getByText("直接打分（numeric）"));
    expect(await screen.findByText("直接打分类型不需要刻度表：裁判会直接给出 0–1 之间的分数。")).toBeInTheDocument();
    expect(screen.queryByLabelText("第 1 档标签")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "插入 {scale}" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toMatchObject({ score_type: "numeric", labels: [] });
  });

  it("rejects generation parameters that are not a JSON object", async () => {
    const posts = spyRequests("post", "/judges");
    const { user } = renderRoute("/scoring/judges/new");
    await user.type(await screen.findByLabelText("名称"), "坏参数");
    const gen = screen.getByLabelText("生成参数（JSON）");
    await user.clear(gen);
    await user.paste("{oops");
    expect(await screen.findByText(/生成参数必须是 JSON 对象/)).toBeInTheDocument();
    expect(gen).toHaveAttribute("data-markers", "1");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(posts).toHaveLength(0);
  });

  it("creates a judge template with the literal wire body", async () => {
    const posts = spyRequests("post", "/judges");
    const { router, user } = renderRoute("/scoring/judges/new");
    const name = await screen.findByLabelText("名称");
    await user.type(name, "我的评审");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({
      name: "我的评审",
      description: "",
      score_type: "pattern",
      system_prompt: "",
      prompt_template: DEFAULT_TEMPLATE,
      labels: [
        { label: "A", score: 1, description: "回答正确" },
        { label: "B", score: 0, description: "回答错误" },
      ],
      requires_reference: true,
      default_judge_model: null,
      generation_config: { temperature: 0 },
      repeats: 1,
      aggregation: "mean",
    });
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/scoring\/judges\/jt_/));
    expect(await screen.findByText("编辑裁判模板")).toBeInTheDocument();
  });

  it("asks for a name before saving", async () => {
    const posts = spyRequests("post", "/judges");
    const { user } = renderRoute("/scoring/judges/new");
    await user.click(await screen.findByRole("button", { name: "保存" }));
    expect(await screen.findByText("请填写名称")).toBeInTheDocument();
    expect(posts).toHaveLength(0);
  });

  it("saves with Enter in the name field", async () => {
    const posts = spyRequests("post", "/judges");
    const { user } = renderRoute("/scoring/judges/new");
    await user.type(await screen.findByLabelText("名称"), "回车保存{Enter}");
    await waitFor(() => expect(posts).toHaveLength(1));
  });

  it("shows the server's missing_pred error when the check slips through", async () => {
    failRoute("post", "/judges", 400, "judge.missing_pred");
    const { user } = renderRoute("/scoring/judges/new");
    await user.type(await screen.findByLabelText("名称"), "x");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("提示词模板必须包含 {pred}")).toBeInTheDocument();
  });
});

describe("JudgeEditor existing templates", () => {
  it("loads a saved template and updates it with its revision, showing server warnings", async () => {
    const puts = spyRequests("put", "/judges/jt_4p0x2b7h9s");
    const { user } = renderRoute(MINE);
    expect(await screen.findByLabelText("名称")).toHaveValue("0–10 分质量评分");
    expect(screen.getByLabelText("系统提示")).toHaveValue("你是严格的评审。");
    expect(screen.getByLabelText("第 3 档标签")).toHaveValue("0");
    expect(screen.getByLabelText("生成参数（JSON）")).toHaveValue('{\n  "temperature": 0,\n  "max_tokens": 1024\n}');

    await setTemplate(user, "[回答]{pred}\n{scale}");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].body).toMatchObject({
      name: "0–10 分质量评分",
      prompt_template: "[回答]{pred}\n{scale}",
      generation_config: { temperature: 0, max_tokens: 1024 },
      default_judge_model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
      revision: 2,
    });
    // the server's save-time warning is shown in addition to the live hint
    expect(await screen.findAllByText(/没有 \{gold\}/)).not.toHaveLength(0);
  });

  it("offers the latest version on a revision conflict", async () => {
    const current = { ...db.judges[1], name: "别人改的", revision: 3 };
    failRoute("put", "/judges/jt_4p0x2b7h9s", 409, "studio.revision_conflict", { current });
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("对象已被修改", { selector: ".ant-modal-confirm-title" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "载入最新" }));
    await waitFor(() => expect(screen.getByLabelText("名称")).toHaveValue("别人改的"));
  });

  it("shows built-in templates read-only and lets you save them as", async () => {
    const { router, user } = renderRoute("/scoring/judges/builtin%3Astrict-correctness");
    expect(
      await screen.findByText("内置对象只读。点“另存为”会基于它创建一份自己的版本，之后可以随意修改。"),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("名称")).toBeDisabled();
    expect(template()).toHaveAttribute("readonly");
    expect(screen.getByRole("radio", { name: "分档（pattern）" })).toBeDisabled();
    expect(screen.getByLabelText("第 1 档标签")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "保存" })).not.toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "另存为" })[0]);
    await waitFor(() => expect(router.state.location.search).toBe("?from=builtin%3Astrict-correctness"));
    expect(await screen.findByLabelText("名称")).toHaveValue("严格对错（副本）");
    expect(screen.getByLabelText("名称")).toBeEnabled();
    expect(screen.getByLabelText("第 1 档标签")).toBeEnabled();
  });
});

describe("JudgeEditor preview", () => {
  it("renders the prompt with the scale and the automatically appended reply format", async () => {
    const posts = spyRequests("post", "/judges/render");
    renderRoute(MINE);
    const prompt = await screen.findByLabelText("完整提示词");
    await waitFor(() => expect(prompt).toHaveTextContent("- 10：完全正确且完整"));
    expect(prompt).toHaveTextContent("- 5：部分正确");
    expect(prompt).toHaveTextContent("- 0：错误或未作答");
    expect(prompt).toHaveTextContent("[问题] 2 加 3 等于几？");
    expect(prompt).toHaveTextContent("[回答] 答案是 5");
    expect(prompt).not.toHaveTextContent("{scale}");
    const format = within(prompt).getByTestId("format-instruction");
    expect(format).toHaveTextContent('"verdict": one of "0", "10", "5"');
    expect(format).toHaveAttribute("title", "自动追加的回复格式");
    expect(screen.getByText(/高亮部分是系统自动追加的“回复格式”要求/)).toBeInTheDocument();
    expect(screen.getByText("你是严格的评审。", { selector: "pre" })).toBeInTheDocument();

    expect(posts[0].body).toMatchObject({
      template: { score_type: "pattern", labels: [{ label: "10", score: 1, description: "完全正确且完整" }, {}, {}] },
      sample: { question: "2 加 3 等于几？", pred: "答案是 5", gold: "5" },
    });
  });

  it("re-renders when the sample or the template changes", async () => {
    const { user } = renderRoute(MINE);
    const prompt = await screen.findByLabelText("完整提示词");
    await waitFor(() => expect(prompt).toHaveTextContent("答案是 5"));
    const pred = screen.getByLabelText("{pred} 模型回答");
    await user.clear(pred);
    await user.type(pred, "我不知道");
    await waitFor(() => expect(screen.getByLabelText("完整提示词")).toHaveTextContent("[回答] 我不知道"));

    await user.clear(screen.getByLabelText("第 2 档说明"));
    await user.type(screen.getByLabelText("第 2 档说明"), "基本对");
    await waitFor(() => expect(screen.getByLabelText("完整提示词")).toHaveTextContent("- 5：基本对"));
  });

  it("uses the numeric reply format for a direct-score template", async () => {
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("完整提示词");
    await user.click(screen.getByText("直接打分（numeric）"));
    const format = await screen.findByTestId("format-instruction");
    await waitFor(() => expect(format).toHaveTextContent('"score": a number between 0 and 1'));
  });
});

describe("JudgeEditor test run", () => {
  it("grades the sample with the recommended model and shows verdict, score, reasoning and raw reply", async () => {
    const posts = spyRequests("post", "/judges/test");
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("完整提示词");
    await user.click(screen.getByText("试评", { selector: "[role=tab]" }));
    await user.click(await runButton());

    const results = await screen.findByLabelText("试评结果");
    const row = within(results).getAllByRole("row")[1];
    expect(within(row).getByText("10")).toBeInTheDocument();
    expect(within(row).getByText("答案正确")).toBeInTheDocument();
    expect(within(row).getByText("1320 ms")).toBeInTheDocument();
    expect(posts[0].body).toMatchObject({
      judge_model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
      api_keys: {},
      rows: [{ question: "2 加 3 等于几？", pred: "答案是 5", gold: "5" }],
      template: { score_type: "pattern", name: "0–10 分质量评分" },
    });

    await user.click(within(row).getByRole("button", { name: "展开行" }));
    expect(await screen.findByText('{"reasoning":"答案正确","verdict":"10"}')).toBeInTheDocument();
  });

  it("shows a per-row parse failure with the localized message", async () => {
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("完整提示词");
    await user.click(screen.getByText("试评", { selector: "[role=tab]" }));
    await user.click(await addRowButton());
    await user.type(screen.getByLabelText("样例 2 的 question"), "空回答");
    await user.click(await runButton());
    expect(await screen.findByText("裁判回复无法解析：no JSON object found in the reply")).toBeInTheDocument();
    // the first row was graded fine, the second failed
    expect(within(screen.getByLabelText("试评结果")).getByText("答案正确")).toBeInTheDocument();
  });

  it("limits the sample table to 5 rows and lets rows be removed", async () => {
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("完整提示词");
    await user.click(screen.getByText("试评", { selector: "[role=tab]" }));
    for (let i = 0; i < 4; i++) fireEvent.click(await addRowButton());
    expect(await addRowButton()).toBeDisabled();
    expect(screen.getByText("样例 5")).toBeInTheDocument();
    await user.click(screen.getByLabelText("删除样例 5"));
    expect(screen.queryByText("样例 5")).not.toBeInTheDocument();
    expect(await addRowButton()).toBeEnabled();
  });

  it("needs a judge model before it can run", async () => {
    const { user } = renderRoute("/scoring/judges/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByText("试评", { selector: "[role=tab]" }));
    expect(await screen.findByText("请先选择一个裁判模型。")).toBeInTheDocument();
    expect((await runButton()).disabled).toBe(true);
  });

  it("asks for the API key of a per-run endpoint and sends it with the request", async () => {
    db.judges[1].default_judge_model = { source: "endpoint", endpoint_id: "ep_9d3f0w2k5p", model: "deepseek-chat" };
    const posts = spyRequests("post", "/judges/test");
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("完整提示词");
    await user.click(screen.getByText("试评", { selector: "[role=tab]" }));
    await user.click(await runButton());
    const key = await screen.findByLabelText("DeepSeek 的 API Key");
    await user.type(key, "sk-test");
    await user.click(within(key.closest(".ant-modal") as HTMLElement).getByText("继续"));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toMatchObject({
      judge_model: { source: "endpoint", endpoint_id: "ep_9d3f0w2k5p", model: "deepseek-chat" },
      api_keys: { ep_9d3f0w2k5p: "sk-test" },
    });
    expect(await screen.findByText("答案正确")).toBeInTheDocument();
  });

  it("shows a request error", async () => {
    failRoute("post", "/judges/test", 500, "studio.internal");
    const { user } = renderRoute(MINE);
    await screen.findByLabelText("完整提示词");
    await user.click(screen.getByText("试评", { selector: "[role=tab]" }));
    await user.click(await runButton());
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
  });
});
