import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { defaultScorerCode } from "../src/pages/scoring/scorerTemplates";
import { server } from "./server";
import { failRoute, findLoading, hangRoute, renderRoute, spyRequests } from "./utils";

type User = ReturnType<typeof renderRoute>["user"];

const DIV_CODE = "def score(sample, prediction, extracted, reference):\n    return 1 / int(sample['n'])\n";
const code = () => screen.getByLabelText("scorer.py") as HTMLTextAreaElement;

async function setCode(user: User, text: string) {
  await user.clear(code());
  await user.paste(text);
}

async function setCell(user: User, label: string, text: string) {
  const cell = screen.getByLabelText(label);
  await user.clear(cell);
  await user.paste(text);
}

describe("ScorerEditor loading and errors", () => {
  it("shows a skeleton while the scorer loads", async () => {
    hangRoute("get", "/scorers/*");
    renderRoute("/scoring/scorers/exact_or_contains");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the not-found error with a way back", async () => {
    failRoute("get", "/scorers/*", 404, "studio.not_found", { kind: "scorer", id: "nope" });
    renderRoute("/scoring/scorers/nope");
    expect(await screen.findByRole("alert")).toHaveTextContent("对象不存在或已被删除");
    expect(screen.getByRole("link", { name: "返回列表" })).toBeInTheDocument();
  });
});

describe("ScorerEditor create", () => {
  it("starts from a commented template and one example row", async () => {
    renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    expect(code().value).toBe(defaultScorerCode("zh"));
    expect(code().value).toContain("def score(sample, prediction, extracted, reference):");
    expect(code().value).toContain("返回值（三选一）");
    expect(screen.getByLabelText("名称")).toBeEnabled();
    expect(screen.getByLabelText("样例行 1 的 sample")).toHaveValue('{"must":"Paris"}');
    expect(screen.getByLabelText("样例行 1 的 prediction")).toHaveValue("The answer is: Paris");
    expect(screen.getByLabelText("样例行 1 的 reference")).toHaveValue("Paris");
  });

  it("validates the name before saving", async () => {
    const posts = spyRequests("post", "/scorers");
    const { user } = renderRoute("/scoring/scorers/new");
    const name = await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("请填写名称")).toBeInTheDocument();
    await user.type(name, "Bad Name");
    expect(await screen.findByText(/名称只能用小写字母、数字、下划线和连字符/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(posts).toHaveLength(0);
    await user.clear(name);
    await user.type(name, "ok_name-1");
    await waitFor(() => expect(screen.queryByText(/名称只能用小写字母/)).not.toBeInTheDocument());
  });

  it("creates a scorer with the literal wire body, examples included, and opens it", async () => {
    const posts = spyRequests("post", "/scorers");
    const { router, user } = renderRoute("/scoring/scorers/new");
    await user.type(await screen.findByLabelText("名称"), "kw_hit");
    await user.type(screen.getByLabelText("说明"), "关键词命中");
    await user.click(screen.getByRole("combobox", { name: "报告指标" }));
    await user.click(await screen.findByTitle("contains_all"));
    await user.click(screen.getByRole("button", { name: "保存" }));

    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({
      name: "kw_hit",
      description: "关键词命中",
      report_metric: "contains_all",
      code: defaultScorerCode("zh"),
      examples: [
        { sample: { must: "Paris" }, prediction: "The answer is: Paris", extracted: "Paris", reference: "Paris" },
      ],
    });
    expect(posts[0].headers.get("X-Studio-Client")).toBe("1");
    await waitFor(() => expect(router.state.location.pathname).toBe("/scoring/scorers/kw_hit"));
    expect(await screen.findByText("编辑评分函数")).toBeInTheDocument();
    expect(screen.getByLabelText("名称")).toBeDisabled();
  });

  it("saves with Enter pressed in the name field", async () => {
    const posts = spyRequests("post", "/scorers");
    const { user } = renderRoute("/scoring/scorers/new");
    await user.type(await screen.findByLabelText("名称"), "enter_save{Enter}");
    await waitFor(() => expect(posts).toHaveLength(1));
  });

  it("shows the server's already_exists error", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await user.type(await screen.findByLabelText("名称"), "exact_or_contains");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("同名对象已存在")).toBeInTheDocument();
  });

  it("marks the lines the server reports for invalid code", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await user.type(await screen.findByLabelText("名称"), "bad_code");
    await setCode(user, "import os\n\ndef score(a, b, c):\n    return 1\n");
    expect(code()).not.toHaveAttribute("data-markers", "3");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("评分函数代码有误")).toBeInTheDocument();
    await waitFor(() => expect(code()).toHaveAttribute("data-markers", "3"));
    await user.click(screen.getByRole("button", { name: /查看 1 条详情/ }));
    expect(await screen.findByText(/score\(\) takes 3 parameters, expected 4/)).toBeInTheDocument();
    // editing the code drops the stale marker
    await user.type(code(), " ");
    await waitFor(() => expect(code()).toHaveAttribute("data-markers", ""));
  });
});

describe("ScorerEditor existing scorer", () => {
  it("loads the saved scorer and updates it with its revision and the edited examples", async () => {
    const puts = spyRequests("put", "/scorers/exact_or_contains");
    const { user } = renderRoute("/scoring/scorers/exact_or_contains");
    expect(await screen.findByLabelText("名称")).toHaveValue("exact_or_contains");
    expect(screen.getByLabelText("名称")).toBeDisabled();
    expect(code().value).toContain("if extracted.strip() == str(reference).strip():");
    expect(screen.getByLabelText("说明")).toHaveValue("抽取结果等于参考答案记 1；否则看源数据 must 列是否出现");

    await user.clear(screen.getByLabelText("样例行 1 的 prediction"));
    await user.type(screen.getByLabelText("样例行 1 的 prediction"), "Paris!");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].body).toEqual({
      name: "exact_or_contains",
      description: "抽取结果等于参考答案记 1；否则看源数据 must 列是否出现",
      report_metric: "accuracy",
      code: db.scorers[0].code,
      examples: [{ sample: { must: "Paris" }, prediction: "Paris!", extracted: "Paris", reference: "Paris" }],
      revision: 3,
    });
    expect(await screen.findByText("已保存")).toBeInTheDocument();
  });

  it("lets the user overwrite after a revision conflict", async () => {
    const current = { ...db.scorers[0], description: "别人改的", revision: 4 };
    server.use(
      http.put(
        "*/api/v1/studio/scorers/exact_or_contains",
        () =>
          HttpResponse.json(
            { error: { code: "studio.revision_conflict", message: "conflict", params: { current }, details: [] } },
            { status: 409 },
          ),
        { once: true },
      ),
    );
    const puts = spyRequests("put", "/scorers/exact_or_contains");
    const { user } = renderRoute("/scoring/scorers/exact_or_contains");
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("对象已被修改", { selector: ".ant-modal-confirm-title" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "覆盖" }));
    await waitFor(() => expect(puts).toHaveLength(2));
    expect((puts[1].body as { revision: number }).revision).toBe(4);
  });

  it("loads the latest version when the user declines to overwrite", async () => {
    const current = { ...db.scorers[0], description: "别人改的", revision: 4 };
    failRoute("put", "/scorers/exact_or_contains", 409, "studio.revision_conflict", { current });
    const { user } = renderRoute("/scoring/scorers/exact_or_contains");
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await user.click(await screen.findByRole("button", { name: "载入最新" }));
    await waitFor(() => expect(screen.getByLabelText("说明")).toHaveValue("别人改的"));
  });
});

describe("ScorerEditor help drawer", () => {
  it("shows the contract and three examples and replaces the code with one", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await user.click(await screen.findByRole("button", { name: "帮助" }));
    expect(await screen.findByText("函数约定")).toBeInTheDocument();
    expect(screen.getByText("关键词命中")).toBeInTheDocument();
    expect(screen.getByText("数值容差")).toBeInTheDocument();
    expect(screen.getByText("JSON 字段比对")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /^用示例：/ })).toHaveLength(3);

    await user.click(screen.getByRole("button", { name: "用示例：数值容差" }));
    expect(code().value).toContain("相对误差不超过 1%");
    expect(code().value).toContain("float(str(extracted)");
    expect(await screen.findByText("已替换为示例代码")).toBeInTheDocument();
  });

  it("closes with Escape", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await user.click(await screen.findByRole("button", { name: "帮助" }));
    const title = await screen.findByText("评分函数帮助");
    const drawer = title.closest(".ant-drawer") as HTMLElement;
    expect(drawer).toHaveClass("ant-drawer-open");
    fireEvent.keyDown(drawer.querySelector(".ant-drawer-content-wrapper") ?? drawer, { key: "Escape", keyCode: 27 });
    await waitFor(() => expect(screen.queryByText("评分函数帮助")).not.toBeInTheDocument());
  });
});

describe("ScorerEditor test run", () => {
  it("runs the sample rows without saving and shows the summary", async () => {
    const posts = spyRequests("post", "/scorers/test");
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "运行" }));

    expect(await screen.findByText("exact=True")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "成功" })).toBeInTheDocument();
    expect(screen.getByText("0.1 ms")).toBeInTheDocument();
    expect(screen.getByText("共 1 行，成功 1，失败 0，平均分 1")).toBeInTheDocument();
    expect(posts[0].body).toEqual({
      code: defaultScorerCode("zh"),
      rows: [{ sample: { must: "Paris" }, prediction: "The answer is: Paris", extracted: "Paris", reference: "Paris" }],
      from_task: null,
    });
  });

  it("shows a ZeroDivisionError row with its line, a traceback and marks the editor", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await setCode(user, DIV_CODE);
    await setCell(user, "样例行 1 的 sample", '{"n": "2"}');
    await user.click(screen.getByRole("button", { name: "添加样例行" }));
    await setCell(user, "样例行 2 的 sample", '{"n": "0"}');
    await user.click(screen.getByRole("button", { name: "运行" }));

    expect(await screen.findByText("ZeroDivisionError: division by zero (第 2 行)")).toBeInTheDocument();
    expect(screen.getByText("0.5")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "失败" })).toBeInTheDocument();
    expect(code()).toHaveAttribute("data-markers", "2");
    expect(screen.getByText("共 2 行，成功 1，失败 1，平均分 0.5")).toBeInTheDocument();

    // only the failing row can be expanded; antd still renders an inert spacer button on the OK row
    const failedRow = screen.getByText("ZeroDivisionError: division by zero (第 2 行)").closest("tr")!;
    await user.click(within(failedRow).getByRole("button", { name: "展开行" }));
    expect(await screen.findByText(/Traceback \(most recent call last\)/)).toBeInTheDocument();
  });

  it("shows a load error as a red alert and marks the editor line", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await setCode(user, "def score(sample, prediction, extracted, reference:\n    return 1\n");
    await user.click(screen.getByRole("button", { name: "运行" }));
    const alert = await screen.findByText("代码无法加载");
    expect(alert.closest("[role=alert]")).toHaveTextContent("SyntaxError: '(' was never closed (第 1 行)");
    expect(code()).toHaveAttribute("data-markers", "1");
    expect(screen.queryByText(/^共 \d+ 行/)).not.toBeInTheDocument();
  });

  it("explains a timeout and the configurable limit", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await setCode(user, "def score(sample, prediction, extracted, reference):\n    while True:\n        pass\n");
    await user.click(screen.getByRole("button", { name: "运行" }));
    const alert = (await screen.findByText("试运行超时")).closest("[role=alert]")!;
    expect(alert).toHaveTextContent("EVALSCOPE_STUDIO_SCORER_TIMEOUT");
    expect(alert).toHaveTextContent("默认 20 秒");
  });

  it("shows what the code printed", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await setCode(
      user,
      'def score(sample, prediction, extracted, reference):\n    print("debug-output")\n    return 1\n',
    );
    await user.click(screen.getByRole("button", { name: "运行" }));
    expect(await screen.findByText("标准输出（print）")).toBeInTheDocument();
    expect(screen.getByText("debug-output", { selector: "pre" })).toBeInTheDocument();
  });

  it("refuses to run while a sample is not valid JSON", async () => {
    const posts = spyRequests("post", "/scorers/test");
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await setCell(user, "样例行 1 的 sample", "{oops");
    expect(await screen.findByText("第 1 行的 sample 不是合法的 JSON 对象")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "运行" }));
    expect(posts).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("请填写名称")).toBeInTheDocument();
  });

  it("adds and removes sample rows", async () => {
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "添加样例行" }));
    expect(screen.getByLabelText("样例行 2 的 prediction")).toHaveValue("");
    await user.click(screen.getByRole("button", { name: "删除样例行 1" }));
    expect(screen.queryByLabelText("样例行 2 的 prediction")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "删除样例行 1" }));
    expect(await screen.findByText("还没有样例行")).toBeInTheDocument();
  });

  it("shows a request error", async () => {
    failRoute("post", "/scorers/test", 500, "studio.internal");
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "运行" }));
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
  });
});

describe("ScorerEditor import from a task", () => {
  it("runs on rows the server takes from a finished task", async () => {
    const posts = spyRequests("post", "/scorers/test");
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByText("从任务导入"));
    const run = screen.getByRole("button", { name: "运行" });
    expect(run).toBeDisabled();

    await user.click(screen.getByLabelText("已完成的任务"));
    await user.click(await screen.findByTitle("gpt-4o-mini 快速体检 · gpt-4o-mini · OpenAI 官方"));
    await waitFor(() => expect(screen.getByLabelText("基准")).toBeEnabled());
    expect(run).toBeEnabled();
    await user.click(run);

    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({
      code: defaultScorerCode("zh"),
      rows: null,
      from_task: {
        task_id: "st-20261021-120000-b8c9",
        benchmark: "builtin:gsm8k",
        subset: null,
        limit: 20,
        only_wrong: false,
      },
    });
    // the server returns the rows it took: numbered, with their extracted answer and reference
    expect(await screen.findByText("#1")).toBeInTheDocument();
    expect(screen.getByText("#20")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "抽取结果" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "参考答案" })).toBeInTheDocument();
    const first = screen.getByText("#1").closest("tr") as HTMLElement;
    await user.click(within(first).getByRole("button", { name: /展开|expand/i }));
    expect(await screen.findByText("模型原始输出")).toBeInTheDocument();
    expect(screen.getByText("源数据行（sample）")).toBeInTheDocument();
  });

  it("can restrict to wrong answers and a smaller limit", async () => {
    const posts = spyRequests("post", "/scorers/test");
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByText("从任务导入"));
    await user.click(screen.getByLabelText("已完成的任务"));
    await user.click(await screen.findByTitle("gpt-4o-mini 快速体检 · gpt-4o-mini · OpenAI 官方"));
    await user.click(screen.getByRole("checkbox", { name: "只看错题" }));
    const limit = screen.getByLabelText("最多取");
    await user.clear(limit);
    await user.type(limit, "5");
    await user.click(screen.getByRole("button", { name: "运行" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toMatchObject({ from_task: { limit: 5, only_wrong: true } });
  });

  it("explains when no finished task exists", async () => {
    server.use(
      http.get("*/api/v1/studio/tasks", () =>
        HttpResponse.json({ items: [], page: 1, page_size: 100, total: 0, counts: {} }),
      ),
    );
    const { user } = renderRoute("/scoring/scorers/new");
    await screen.findByLabelText("名称");
    await user.click(screen.getByText("从任务导入"));
    await user.click(screen.getByLabelText("已完成的任务"));
    expect(await screen.findByText("还没有已完成的任务")).toBeInTheDocument();
  });
});
