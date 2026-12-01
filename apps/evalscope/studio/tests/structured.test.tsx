// Structured output and tool calls (api.md §13): scoring-page playground, benchmark editor (tool_call kind,
// JSON settings), results (summary, category filter, per-sample view) and the pre-run engine probe.
import { render, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { AppProviders, makeQueryClient } from "../src/App";
import { StudioApiError } from "../src/api/client";
import type { StudioTaskSpec, Suite } from "../src/api/types";
import { ErrorAlert } from "../src/components/ErrorAlert";
import { ToolSupportCheck } from "../src/components/structured/ToolSupportCheck";
import { diffRows } from "../src/components/structured/jsonDiff";
import { db } from "../src/mocks/db";
import { NO_TOOLS_MODEL } from "../src/mocks/handlers/structured";
import { STRUCT_TASK_ID } from "../src/mocks/structuredFixtures";
import { server } from "./server";
import { failRoute, renderRoute, spyRequests } from "./utils";
import { installXhrFormData } from "./xhr-formdata";

installXhrFormData();

const button = (text: string) => screen.getByText(text).closest("button") as HTMLButtonElement;

// ------------------------------------------------------------------ scoring page playground

describe("scoring page: structured & tool-call scorers", () => {
  it("lists the built-in scorers and error categories and scores the sample JSON rows", async () => {
    const posts = spyRequests("post", "/structured/test");
    const { user } = renderRoute("/scoring?tab=structured");
    expect(await screen.findByText("工具调用匹配")).toBeInTheDocument();
    expect(screen.getByText("JSON Schema 校验")).toBeInTheDocument();
    expect(screen.getByText("unexpected_call", { selector: "code" })).toBeInTheDocument();
    expect(screen.getByLabelText("样例 1 的模型输出")).toHaveValue(
      '{"reasoning": "Water boils at 100 °C at sea level.", "answer": "B"}',
    );
    await user.click(button("试运行"));
    expect(await screen.findByTestId("trial-summary")).toHaveTextContent("共 3 行：通过 1，失败 2");
    expect(screen.getAllByText("答案错误").length).toBeGreaterThan(0);
    expect(screen.getAllByText("不是合法 JSON").length).toBeGreaterThan(0);
    const body = posts[0].body as { kind: string; benchmark_kind: string; rows: { choices: string[] }[] };
    expect(body.kind).toBe("json");
    expect(body.benchmark_kind).toBe("mcq");
    expect(body.rows[0].choices).toEqual(["90", "100", "110"]);
  });

  it("switches to tool calls, applies the matching options and reports the categories", async () => {
    const posts = spyRequests("post", "/structured/test");
    const { user } = renderRoute("/scoring?tab=structured");
    await screen.findByText("工具调用匹配");
    await user.click(screen.getByText("工具调用", { selector: ".ant-segmented-item-label" }));
    expect(await screen.findByLabelText("样例 1 的模型 tool_calls")).toBeInTheDocument();
    await user.click(screen.getByLabelText("字符串规范化"));
    await user.click(await screen.findByTitle("去空白并忽略大小写"));
    await user.click(button("试运行"));
    expect(await screen.findByTestId("trial-summary")).toHaveTextContent("共 3 行：通过 1，失败 2");
    expect(screen.getAllByText("参数错").length).toBeGreaterThan(0);
    expect(screen.getAllByText("不应调用却调用").length).toBeGreaterThan(0);
    const body = posts[0].body as { kind: string; tool_call: Record<string, unknown>; rows: unknown[] };
    expect(body.kind).toBe("tool_call");
    expect(body.tool_call).toMatchObject({ tool_choice: "auto", string_normalize: "trim_lower", order: "any" });
    expect(body.rows[2]).toMatchObject({ expect_call: false, expected_calls: null });
  });

  it("shows a request error from the try-out", async () => {
    failRoute("post", "/structured/test", 400, "studio.invalid_request", {}, "rows: bad");
    const { user } = renderRoute("/scoring?tab=structured");
    await screen.findByText("工具调用匹配");
    await user.click(button("试运行"));
    const alerts = await screen.findAllByRole("alert");
    expect(alerts.some((a) => /rows: bad|请求/.test(a.textContent ?? ""))).toBe(true);
    expect(screen.queryByTestId("trial-summary")).not.toBeInTheDocument();
  });

  it("shows an error state when the catalog fails", async () => {
    failRoute("get", "/catalog/structured-scorers", 500, "studio.internal");
    renderRoute("/scoring?tab=structured");
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });
});

// ------------------------------------------------------------------ benchmark editor

const TOOLS = [
  {
    type: "function",
    function: {
      name: "get_weather",
      parameters: { type: "object", properties: { city: { type: "string" } }, required: ["city"] },
    },
  },
];
const TOOL_JSONL =
  [
    {
      id: "t1",
      question: "Weather in Paris?",
      tools: TOOLS,
      tool_calls: [{ name: "get_weather", arguments: { city: "Paris" } }],
    },
    { id: "t2", question: "Say hello", tools: TOOLS, tool_calls: [], should_call: false },
  ]
    .map((r) => JSON.stringify(r))
    .join("\n") + "\n";

const MCQ_CSV =
  "question,A,B,C,answer\n" + "Boiling point of water in C?,90,100,110,B\n" + "Colour of the sky?,blue,green,red,A\n";

async function upload(user: UserEvent, name: string, content: string) {
  const input = (await screen.findByLabelText("上传数据文件")) as HTMLInputElement;
  await user.upload(input, new File([content], name, { type: "application/json" }));
  expect(await screen.findByText(/^本次上传：1 个文件/)).toBeInTheDocument();
}

describe("benchmark editor: tool-call benchmarks", () => {
  it("suggests the tool_call kind, maps the slots, previews and POSTs tool settings", async () => {
    const posts = spyRequests("post", "/benchmarks");
    const { user } = renderRoute("/datasets/benchmarks/new");
    await upload(user, "tools.jsonl", TOOL_JSONL);
    await user.click(button("下一步"));
    expect(await screen.findByLabelText("工具调用（tool_call）")).toBeChecked();
    expect(screen.getByLabelText("问题列（可加系统提示）")).toBeChecked();
    expect(screen.getAllByLabelText("tools 列")[0].closest(".ant-select")).toHaveTextContent("tools");
    expect(await screen.findByText("Weather in Paris?", { selector: ".studio-bubble" })).toBeInTheDocument();
    expect(screen.getByText(/共 2 行 · 错误 0/)).toBeInTheDocument();

    await user.click(button("下一步"));
    expect(await screen.findByText("工具调用评分")).toBeInTheDocument();
    expect(screen.queryByText("Python 评分函数")).not.toBeInTheDocument();
    await user.click(screen.getByLabelText("严格（JSON 类型也要一致）"));
    await user.click(screen.getByLabelText("允许多出期望之外的参数（如可选参数）"));
    await user.click(button("下一步"));
    await user.click(await screen.findByText("创建基准"));
    await waitFor(() => expect(posts).toHaveLength(1));
    const body = posts[0].body as { kind: string; mapping: Record<string, unknown>; scoring: Record<string, unknown> };
    expect(body.kind).toBe("tool_call");
    expect(body.mapping).toMatchObject({
      input: { field: "question" },
      tools: { field: "tools" },
      tool_calls: { field: "tool_calls" },
      should_call: { field: "should_call" },
      messages: null,
      reference: null,
      choices: null,
      answer: null,
    });
    expect(body.scoring).toEqual({
      extractor_id: null,
      metrics: [],
      scorer: null,
      judge_template_id: null,
      tool_call: {
        tool_choice: "auto",
        arguments: "strict",
        ignore_fields: [],
        number_tolerance: 1e-6,
        string_normalize: "trim",
        order: "any",
        allow_extra_calls: false,
        allow_extra_args: true,
        validate_schema: true,
      },
    });
  });

  it("asks for the messages column when the conversation comes from messages", async () => {
    const { user } = renderRoute("/datasets/benchmarks/new");
    await upload(user, "tools.jsonl", TOOL_JSONL);
    await user.click(button("下一步"));
    await user.click(await screen.findByLabelText("messages 列（多轮对话）"));
    expect(await screen.findByText("请先选择必填字段：对话 messages。")).toBeInTheDocument();
    expect(screen.queryByLabelText("问题列")).not.toBeInTheDocument();
  });
});

describe("benchmark editor: JSON output settings", () => {
  it("enables constrained JSON with a custom schema and a field scorer, validating the schema text", async () => {
    const posts = spyRequests("post", "/benchmarks");
    const { user } = renderRoute("/datasets/benchmarks/new");
    await upload(user, "quiz.csv", MCQ_CSV);
    await user.click(button("下一步"));
    await screen.findByLabelText("选择题（mcq）");
    await user.click(button("下一步"));
    await user.click(await screen.findByRole("switch", { name: "要求模型用 JSON 作答" }));
    expect(screen.getByText(/部署需开启 reasoning parser/)).toBeInTheDocument();
    expect(screen.getByText(/选择题：\{"reasoning": string/)).toBeInTheDocument();

    await user.click(screen.getByLabelText("自定义"));
    const editor = screen.getByLabelText("JSON Schema 编辑器") as HTMLTextAreaElement;
    expect(editor.value).toContain('"enum"');
    await user.clear(editor);
    await user.paste("{not json");
    expect(await screen.findByText(/不是合法 JSON/)).toBeInTheDocument();
    await user.clear(editor);
    await user.paste('{"type": "object", "properties": {"x": {"type": "strange"}}}');
    expect(await screen.findByText('未知的类型 "strange"')).toBeInTheDocument();
    await user.click(button("插入示例"));
    expect(editor.value).toContain('"temperature"');

    const answerPath = screen.getByLabelText("答案字段路径");
    await user.clear(answerPath);
    await user.type(answerPath, "city");
    await user.click(screen.getByLabelText("评分方式"));
    await user.click(await screen.findByTitle("字段级比较"));
    expect(screen.getByLabelText("第 1 个字段的路径")).toHaveValue("city");
    await user.click(button("添加字段"));
    await user.type(screen.getByLabelText("第 2 个字段的路径"), "tags");

    await user.click(button("下一步"));
    await user.click(await screen.findByText("创建基准"));
    await waitFor(() => expect(posts).toHaveLength(1));
    const scoring = (posts[0].body as { scoring: { structured: Record<string, unknown> } }).scoring;
    expect(scoring.structured).toMatchObject({
      enabled: true,
      mode: "json_schema",
      schema_source: "custom",
      answer_path: "city",
      fallback: true,
      json_schema: { type: "object", required: ["city", "temperature", "tags"] },
      scorer: {
        type: "fields",
        fields: [
          { path: "city", compare: "exact", normalize: "trim_lower" },
          { path: "tags", compare: "exact", normalize: "trim" },
        ],
      },
    });
  });
});

// ------------------------------------------------------------------ results

describe("results: structured and tool-call samples", () => {
  it("summarises modes and errors, filters by category and shows the tool-call diff", async () => {
    const { user, router } = renderRoute(`/tasks/${STRUCT_TASK_ID}/results?benchmark=custom%3Aweather-tools`);
    const panel = await screen.findByTestId("structured-summary");
    expect(panel.querySelector(".ant-card-head-title")).toHaveTextContent("工具调用");
    expect(within(panel).getByText("参数错 · 1")).toBeInTheDocument();
    expect(within(panel).getByText("不应调用却调用 · 1")).toBeInTheDocument();
    const rows = () => document.querySelectorAll(".ant-table-tbody tr.ant-table-row");
    await waitFor(() => expect(rows()).toHaveLength(3));

    await user.click(within(panel).getByText("不应调用却调用 · 1"));
    await waitFor(() => expect(router.state.location.search).toContain("error_category=unexpected_call"));
    await waitFor(() => expect(rows()).toHaveLength(1));
    await user.click(rows()[0] as HTMLElement);
    const view = await screen.findByTestId("structured-check");
    expect(within(view).getByText("这一题期望模型不调用工具")).toBeInTheDocument();
    expect(within(view).getByText("（没有调用）")).toBeInTheDocument();
    expect(within(view).getByText("get_time")).toBeInTheDocument();

    await user.click(within(panel).getByText("清除筛选"));
    await waitFor(() => expect(rows()).toHaveLength(3));
    await user.click(rows()[1] as HTMLElement);
    const unitArgs = () => [...document.querySelectorAll('[data-arg="get_weather.unit"]')] as HTMLElement[];
    await waitFor(() => expect(unitArgs()).toHaveLength(2));
    // both sides of the differing argument are highlighted
    expect(unitArgs()[0]).toHaveClass("studio-diff-bad");
    expect(unitArgs()[0]).toHaveTextContent("fahrenheit");
    const bad = unitArgs()[1];
    const wrong = bad.closest('[data-testid="structured-check"]') as HTMLElement;
    expect(bad).toHaveClass("studio-diff-bad");
    expect(bad).toHaveTextContent("celsius");
    expect(within(wrong).getAllByText("values differ").length).toBeGreaterThan(0);
  });

  it("labels the constraint mode, fallback and parse failure of JSON samples", async () => {
    const { user } = renderRoute(`/tasks/${STRUCT_TASK_ID}/results?benchmark=builtin%3Aarc`);
    const panel = await screen.findByTestId("structured-summary");
    expect(within(panel).getByText("结构化输出")).toBeInTheDocument();
    expect(within(panel).getByText("约束解码")).toBeInTheDocument();
    expect(within(panel).getByText("已降级为提示词")).toBeInTheDocument();
    expect(within(panel).getByText(/response_format json_schema is not supported/)).toBeInTheDocument();
    const stat = within(panel).getByText("解析失败").closest(".ant-statistic") as HTMLElement;
    expect(stat).toHaveTextContent("1");
    const rows = () => document.querySelectorAll(".ant-table-tbody tr.ant-table-row");
    await waitFor(() => expect(rows()).toHaveLength(3));
    await user.click(rows()[0] as HTMLElement);
    const ok = await screen.findByTestId("structured-check");
    expect(within(ok).getByText("解析后的 JSON")).toBeInTheDocument();
    expect(within(ok).getByText("整段即 JSON")).toBeInTheDocument();
    await user.click(rows()[2] as HTMLElement);
    const failed = (await screen.findAllByTestId("structured-check")).at(-1)!;
    expect(within(failed).getByText("没能从输出中解析出 JSON")).toBeInTheDocument();
    expect(within(failed).getByText("这一题降级为提示词模式，原因：")).toBeInTheDocument();
  });

  it("hides the panel for benchmarks without structured data", async () => {
    renderRoute("/tasks/st-20261021-110000-d0e1/results");
    await waitFor(() =>
      expect(document.querySelectorAll(".ant-table-tbody tr.ant-table-row").length).toBeGreaterThan(0),
    );
    expect(screen.queryByTestId("structured-summary")).not.toBeInTheDocument();
  });

  it("diffs JSON leaves and flags the paths named by errors", () => {
    const rows = diffRows(
      { city: "Paris", temperature: 21, tags: ["a", "b"] },
      { city: "Lyon", temperature: 21, extra: true },
      ["city"],
    );
    expect(rows.map((r) => [r.path, r.state, r.flagged])).toEqual([
      ["city", "differs", true],
      ["temperature", "same", false],
      ["tags", "missing", false],
      ["extra", "extra", false],
    ]);
  });
});

// ------------------------------------------------------------------ engine probe before a run

const toolSpec = (model: string): StudioTaskSpec => ({
  name: "fc",
  model: { source: "platform", model },
  suite_id: null,
  benchmarks: [{ ref: "builtin:general_fc", args: {} }],
  params: { limit: 10, disable_thinking: true } as StudioTaskSpec["params"],
  scoring: { judge: null, per_benchmark: {} },
  sandbox: { enabled: false },
  task_config_overrides: {},
});

function renderCheck(spec: StudioTaskSpec) {
  const client = makeQueryClient();
  client.setDefaultOptions({ queries: { retry: false } });
  return render(
    <AppProviders client={client}>
      <ToolSupportCheck spec={spec} />
    </AppProviders>,
  );
}

describe("engine probe before tool-call runs", () => {
  it("passes on an engine with tool calling", async () => {
    const posts = spyRequests("post", "/structured/probe");
    renderCheck(toolSpec("Qwen/Qwen3-0.6B-3a8f"));
    expect(await screen.findByText("已探测：引擎支持工具调用")).toBeInTheDocument();
    expect(posts[0].body).toEqual({
      model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
      checks: ["tools"],
      tool_choice: "auto",
      disable_thinking: true,
    });
  });

  it("blocks with the deployment hint when the engine has no tool calling", async () => {
    renderCheck(toolSpec(NO_TOOLS_MODEL));
    expect(await screen.findByText("该部署没有开启工具调用，不能评测工具调用")).toBeInTheDocument();
    expect(screen.getByText(/--enable-auto-tool-choice --tool-call-parser hermes/)).toBeInTheDocument();
    expect(screen.getByText(/"auto" tool choice requires --enable-auto-tool-choice/)).toBeInTheDocument();
  });

  it("warns when the probe cannot decide, and stays quiet without tool benchmarks", async () => {
    server.use(
      http.post("*/api/v1/studio/structured/probe", () =>
        HttpResponse.json({
          model: { source: "platform", model: "m" },
          json_schema: null,
          tools: {
            supported: null,
            reason: "no_call",
            status: 200,
            latency_ms: 5,
            message: "no call",
            sample: "Hi",
            hint: null,
          },
        }),
      ),
    );
    const { unmount } = renderCheck(toolSpec("m"));
    expect(await screen.findByText(/探测时模型没有调用工具/)).toBeInTheDocument();
    unmount();
    const plain = { ...toolSpec("m"), benchmarks: [{ ref: "builtin:gsm8k", args: {} }] };
    renderCheck(plain);
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByTestId("engine-probe")).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("the wizard shows the probe and the refused task creation for a tool-calling suite", async () => {
    const suite: Suite = {
      id: "builtin:tool-calling",
      builtin: true,
      name: { zh: "工具调用", en: "Tool calling" },
      description: { zh: "General-FunctionCalling 100 题", en: "100 items" },
      benchmarks: [{ ref: "builtin:general_fc", args: {} }],
      params: { limit: 100 },
      requires: [],
      estimate: { samples: 100 },
      available: true,
      unavailable_reason: null,
      revision: 1,
    };
    db.suites.splice(db.suites.length - 1, 0, suite);
    const { user } = renderRoute(`/new?model=${encodeURIComponent(NO_TOOLS_MODEL)}`);
    await user.click(await screen.findByRole("radio", { name: /工具调用/ }));
    await user.click(screen.getByRole("button", { name: "下一步" }));
    expect(await screen.findByText("该部署没有开启工具调用，不能评测工具调用")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "开始评测" }));
    expect(await screen.findByText(/的部署没有开启工具调用（not_enabled）/)).toBeInTheDocument();
  });

  it("localizes task.tools_unsupported", () => {
    const err = new StudioApiError({
      code: "task.tools_unsupported",
      status: 400,
      message: "x",
      params: { model: "Qwen/X", reason: "not_enabled" },
    });
    render(<ErrorAlert error={err} />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Qwen/X 的部署没有开启工具调用（not_enabled），不能评测工具调用。请在部署参数中开启，例如 vLLM：--enable-auto-tool-choice --tool-call-parser hermes",
    );
  });
});
