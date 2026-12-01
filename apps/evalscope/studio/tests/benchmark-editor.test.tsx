import { focusManager } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { server } from "./server";
import { failRoute, renderRoute, spyRequests } from "./utils";
import { installXhrFormData } from "./xhr-formdata";

installXhrFormData();

const FAQ_JSONL =
  [
    { qid: "q1", question: "What is the capital of France?", answer: "Paris", topic: "geo" },
    { qid: "q2", question: "What is 2 + 3?", answer: "5", topic: "math" },
    { qid: "q3", question: "Which is the largest planet?", answer: "Jupiter", topic: "geo" },
  ]
    .map((r) => JSON.stringify(r))
    .join("\n") + "\n";

const MCQ_CSV =
  "question,A,B,C,D,answer\n" +
  "What is the capital of France?,Berlin,Paris,Rome,Madrid,B\n" +
  "What is 2 + 3?,4,5,6,7,B\n";

// The page is large, so queries by text/label are used where possible (role+name queries are slow).
const button = (text: string) => screen.getByText(text).closest("button") as HTMLButtonElement;

async function uploadFile(user: UserEvent, name: string, content: string) {
  const input = (await screen.findByLabelText("上传数据文件")) as HTMLInputElement;
  await user.upload(input, new File([content], name, { type: "application/json" }));
}

async function pick(user: UserEvent, label: string, optionTitle: string) {
  await user.click(screen.getByLabelText(label));
  await user.click(await screen.findByTitle(optionTitle));
}

const next = (user: UserEvent) => user.click(button("下一步"));

/** Upload a file on the new-benchmark page and wait for the parse summary. */
async function startNew(user: UserEvent, name = "faq.jsonl", content = FAQ_JSONL) {
  await uploadFile(user, name, content);
  expect(await screen.findByText(/^本次上传：1 个文件/)).toBeInTheDocument();
}

describe("BenchmarkEditor: new benchmark", () => {
  it("uploads jsonl, shows the columns and the suggested mapping preview", async () => {
    const { user, router } = renderRoute("/datasets/benchmarks/new");
    expect(await screen.findByRole("heading", { name: "新建自定义基准" })).toBeInTheDocument();
    // Next is locked until something is uploaded.
    expect(button("下一步")).toBeDisabled();

    await startNew(user);
    expect(screen.getByText("question", { selector: "code" })).toBeInTheDocument();
    expect(screen.getAllByText("3 / 3").length).toBeGreaterThan(0);
    expect(screen.getAllByText(/What is the capital of France\?/).length).toBeGreaterThan(0);

    await next(user);
    expect(router.state.location.search).toBe("?step=2");
    // Suggested mapping drives the first preview: the question column passed through the prompt template.
    expect(
      await screen.findByText("What is the capital of France?", { selector: ".studio-bubble" }),
    ).toBeInTheDocument();
    expect(screen.getAllByText("Paris").length).toBeGreaterThan(0);
    expect(screen.getByText(/共 3 行 · 错误 0/)).toBeInTheDocument();
    expect(screen.getByText("default 3")).toBeInTheDocument();
  });

  it("flags an unknown column in a question template, offers column tags after '{' and recovers", async () => {
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user);
    await next(user);
    await screen.findByText("What is the capital of France?", { selector: ".studio-bubble" });

    await user.click(screen.getByLabelText("模板"));
    const tpl = screen.getByLabelText("问题模板");
    await user.click(tpl);
    await user.paste("请简要回答：{nope}");
    const errs = await screen.findAllByText(/第 1 行：unknown column \{nope\} in template/);
    expect(errs.length).toBeGreaterThan(0);
    expect(screen.getByText(/共 3 行 · 错误 3/)).toBeInTheDocument();

    // Typing "{" lists the matching columns; the tag is keyboard-operable.
    await user.clear(tpl);
    await user.click(tpl);
    await user.paste("请简要回答：{que");
    const tag = await screen.findByText("question", { selector: ".ant-tag" });
    tag.focus();
    await user.keyboard("{Enter}");
    expect(tpl).toHaveValue("请简要回答：{question}");
    expect(await screen.findByText("请简要回答：What is the capital of France?")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText(/unknown column/)).not.toBeInTheDocument());
  });

  it("scores with a function, names the benchmark and POSTs the literal request", async () => {
    const posts = spyRequests("post", "/benchmarks");
    const { user, router } = renderRoute("/datasets/benchmarks/new");
    await startNew(user);
    await next(user);
    await user.click(screen.getByLabelText("模板"));
    await user.click(screen.getByLabelText("问题模板"));
    await user.paste("请简要回答：{question}");

    await next(user);
    expect(await screen.findByText("渲染后的消息（第一行）")).toBeInTheDocument();
    expect(
      await screen.findByText("请简要回答：What is the capital of France?", { selector: ".studio-bubble" }),
    ).toBeInTheDocument();
    await pick(user, "Python 评分函数", "exact_or_contains");
    // The suggested accuracy metric gives way to the scorer, which reports accuracy itself.
    expect(
      screen.getByText(
        "仅列出适用于当前类型（qa）的指标。评分函数 exact_or_contains 报告的 accuracy 由它计算，不再重复选。",
      ),
    ).toBeInTheDocument();

    await next(user);
    const name = screen.getByLabelText("名称");
    expect(name).toHaveValue("faq"); // suggested from the file name
    await user.clear(name);
    await user.type(name, "my-faq");
    expect(screen.getByText(/保存后注册为 studio_my-faq/)).toBeInTheDocument();
    expect(await screen.findByText("全部有效")).toBeInTheDocument();
    await user.click(button("创建基准"));

    await waitFor(() => expect(posts).toHaveLength(1));
    const body = posts[0].body as Record<string, unknown>;
    expect(body.name).toBe("my-faq");
    expect(body.kind).toBe("qa");
    expect(String(body.upload_id)).toMatch(/^up_/);
    expect(body.display_name).toBe("faq");
    const mapping = body.mapping as Record<string, unknown>;
    expect(mapping.input).toEqual({ template: "请简要回答：{question}" });
    expect(mapping.reference).toEqual({ field: "answer" });
    expect(mapping.id).toEqual({ field: "qid" });
    expect(mapping.choices).toBeNull();
    expect(mapping.keep_fields).toBeNull();
    expect(body.prompt).toEqual({ prompt_template: "{question}", system_prompt: null });
    expect(body.scoring).toEqual({
      extractor_id: null,
      metrics: [],
      scorer: "exact_or_contains",
      judge_template_id: null,
    });
    // Lands on the edit page of the new benchmark, showing what was built per subset.
    await waitFor(() => expect(router.state.location.pathname).toBe("/datasets/benchmarks/my-faq"));
    expect(await screen.findByRole("heading", { name: "编辑基准：faq" })).toBeInTheDocument();
    expect(await screen.findByText("可用")).toBeInTheDocument();
    expect(screen.getAllByText("default 3").length).toBeGreaterThan(0);
  });

  it("lists a scorer made in another tab once the user comes back", async () => {
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user);
    await next(user);
    await next(user);
    expect(await screen.findByText("渲染后的消息（第一行）")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "新建评分函数" })).toHaveAttribute("target", "_blank");
    // the user saves a new scorer in the other tab, then returns to this one
    db.scorers.push({ ...db.scorers[0], name: "made_in_other_tab" });
    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
    });
    await pick(user, "Python 评分函数", "made_in_other_tab");
    act(() => focusManager.setFocused(undefined));
  });

  it("maps a multiple-choice csv: letter columns, answer format and the rendered MCQ prompt", async () => {
    const posts = spyRequests("post", "/benchmarks");
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user, "quiz.csv", MCQ_CSV);
    await next(user);

    // Suggested: options A-D from the letter columns, answer column + letter format.
    expect(await screen.findByLabelText("选择题（mcq）")).toBeChecked();
    const choices = screen.getAllByLabelText("选项列（多选）")[0].closest(".ant-select") as HTMLElement;
    for (const c of ["A", "B", "C", "D"]) expect(within(choices).getByTitle(c)).toBeInTheDocument();
    expect(screen.getByLabelText("字母")).toBeChecked();
    expect(await screen.findByText(/A\) Berlin/)).toBeInTheDocument();
    expect(screen.getAllByText(/ANSWER: \$LETTER/).length).toBeGreaterThan(0);
    expect(screen.getByText("答案是选项字母，如 B。")).toBeInTheDocument();

    // Index format is wrong for letters -> every row reports an error (csv data starts at line 2).
    await user.click(screen.getByLabelText("序号"));
    expect(screen.getByText(/答案是选项序号，从 0 开始/)).toBeInTheDocument();
    expect((await screen.findAllByText(/第 2 行：answer index B out of range/)).length).toBeGreaterThan(0);
    await user.click(screen.getByLabelText("字母"));
    await waitFor(() => expect(screen.queryByText(/out of range/)).not.toBeInTheDocument());

    // mcq defaults: letter extractor + accuracy.
    await next(user);
    expect(await screen.findByText("选项字母")).toBeInTheDocument();
    await next(user);
    await user.click(await screen.findByText("创建基准"));
    await waitFor(() => expect(posts).toHaveLength(1));
    const body = posts[0].body as { kind: string; mapping: Record<string, unknown>; scoring: Record<string, unknown> };
    expect(body.kind).toBe("mcq");
    expect(body.mapping.choices).toEqual({ fields: ["A", "B", "C", "D"] });
    expect(body.mapping.answer).toEqual({ field: "answer", format: "letter" });
    expect(body.mapping.reference).toBeNull();
    expect(body.scoring).toMatchObject({ extractor_id: "builtin:answer-letter", metrics: ["accuracy"] });
  });

  it("flags missing scoring and an invalid name instead of saving; Enter does not submit", async () => {
    const posts = spyRequests("post", "/benchmarks");
    const { user } = renderRoute("/datasets/benchmarks/new");
    // No reference column -> nothing suggested for scoring.
    await startNew(user, "plain.jsonl", '{"prompt":"hello"}\n{"prompt":"world"}\n');
    await next(user);
    await next(user);
    expect(await screen.findByText(/请至少选择一种评分方式/)).toBeInTheDocument();
    await next(user);

    const name = screen.getByLabelText("名称");
    await user.clear(name);
    await user.type(name, "Bad Name{Enter}");
    expect(await screen.findByText(/^名称不合规/)).toBeInTheDocument();
    expect(posts).toHaveLength(0);

    await user.click(button("创建基准"));
    expect(await screen.findByText("还有内容需要补充")).toBeInTheDocument();
    expect(screen.getByText("还没有选择评分方式（指标、评分函数或裁判）")).toBeInTheDocument();
    expect(posts).toHaveLength(0);

    // "去修改" jumps back to the scoring step.
    await user.click(button("去修改"));
    expect(await screen.findByText("渲染后的消息（第一行）")).toBeInTheDocument();
  });

  it("shows same-name conflicts on the name field", async () => {
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user);
    await next(user);
    await next(user);
    await next(user);
    const name = screen.getByLabelText("名称");
    await user.clear(name);
    await user.type(name, "faq");
    await user.click(button("创建基准"));
    expect((await screen.findAllByText("同名基准已存在，请换一个名称")).length).toBeGreaterThan(0);
  });

  it("lists row errors from the upload and in the validation step", async () => {
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user, "bad.jsonl", '{"question":"ok","answer":"1"}\nnot json\n{"question":"fine","answer":"2"}\n');
    expect(screen.getByText(/文件解析发现 1 处问题/)).toBeInTheDocument();
    expect(screen.getByText("1 处错误")).toBeInTheDocument();

    await next(user);
    await next(user);
    await next(user);
    expect(await screen.findByText("1 行有错误")).toBeInTheDocument();
    expect(screen.getByText("共 1 条错误")).toBeInTheDocument();
    expect(screen.getByText("invalid JSON", { selector: "td" })).toBeInTheDocument();

    // The error list downloads as CSV (file, line, reason) built in the browser.
    const blobs: Blob[] = [];
    URL.createObjectURL = (b: Blob | MediaSource) => {
      blobs.push(b as Blob);
      return "blob:errors";
    };
    URL.revokeObjectURL = () => {};
    await user.click(button("下载错误清单（CSV）"));
    expect(blobs).toHaveLength(1);
    const text = await new Promise<string>((resolve) => {
      const r = new FileReader();
      r.onload = () => resolve(String(r.result));
      r.readAsText(blobs[0]);
    });
    expect(text).toContain("文件,行,原因");
    expect(text).toContain("bad.jsonl,2,invalid JSON");
  });

  it("shows server-side mapping errors on the field and in an alert", async () => {
    server.use(
      http.post("*/api/v1/studio/benchmarks", () =>
        HttpResponse.json(
          {
            error: {
              code: "benchmark.mapping_invalid",
              message: "mapping invalid",
              params: {},
              details: [{ path: "mapping.input", message: "column prompt does not exist" }],
            },
          },
          { status: 400 },
        ),
      ),
    );
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user);
    await next(user);
    await next(user);
    await next(user);
    await user.click(button("创建基准"));
    expect(await screen.findByText("字段映射有误")).toBeInTheDocument();
    await user.click(screen.getByText("上一步"));
    await user.click(screen.getByText("上一步"));
    expect(await screen.findByText("column prompt does not exist")).toBeInTheDocument();
  });

  it("reports an upload the server rejects", async () => {
    server.use(
      http.post("*/api/v1/studio/benchmarks/uploads", () =>
        HttpResponse.json(
          { error: { code: "benchmark.empty_file", message: "empty", params: { name: "e.jsonl" }, details: [] } },
          { status: 400 },
        ),
      ),
    );
    const { user } = renderRoute("/datasets/benchmarks/new");
    await uploadFile(user, "e.jsonl", "x");
    expect(await screen.findByText("文件为空：e.jsonl")).toBeInTheDocument();
    expect(button("下一步")).toBeDisabled();
  });

  it("tries an extractor on sample outputs and closes the drawer with Esc", async () => {
    const { user } = renderRoute("/datasets/benchmarks/new");
    await startNew(user);
    await next(user);
    await next(user);
    expect(button("试抽取")).toBeDisabled();
    await pick(user, "答案抽取器", "答案是…");
    await user.click(button("试抽取"));
    const box = await screen.findByLabelText("模型输出（每行一条）");
    await user.click(box);
    await user.paste("Let me think. The answer is: Paris");
    await user.click(button("运行"));
    expect(await screen.findByText("Paris", { selector: "code" })).toBeInTheDocument();
    fireEvent.keyDown(box, { key: "Escape", keyCode: 27 });
    await waitFor(() => expect(screen.queryByLabelText("模型输出（每行一条）")).not.toBeInTheDocument());
  });
});

describe("BenchmarkEditor: edit existing benchmark", () => {
  it("prefills the stored mapping and scoring, then saves with the current revision", async () => {
    const puts = spyRequests("put", "/benchmarks/faq");
    const { user } = renderRoute("/datasets/benchmarks/faq");
    expect(await screen.findByRole("heading", { name: "编辑基准：客服 FAQ" })).toBeInTheDocument();
    // Step 1: existing file with a download link.
    expect(screen.getAllByText("faq.jsonl").length).toBeGreaterThan(0);
    expect(screen.getByText("下载", { selector: "a" })).toHaveAttribute(
      "href",
      "/api/v1/studio/benchmarks/faq/files/faq.jsonl",
    );

    await next(user);
    // Step 2 is prefilled from the stored mapping (template + reference column).
    expect(await screen.findByLabelText("模板")).toBeChecked();
    expect(screen.getByLabelText("问题模板")).toHaveValue("请简要回答：{prompt}");
    const reference = screen.getAllByLabelText("参考答案")[0].closest(".ant-select") as HTMLElement;
    expect(within(reference).getByTitle("gold")).toBeInTheDocument();
    expect(
      await screen.findByText("请简要回答：What is the capital of France?", { selector: ".studio-bubble" }),
    ).toBeInTheDocument();

    await next(user);
    expect(await screen.findByText("答案是…")).toBeInTheDocument();
    expect(screen.getAllByText("exact_or_contains").length).toBeGreaterThan(0);
    await next(user);

    // Name is fixed; rows viewer lists the materialized rows.
    expect(screen.getByLabelText("名称")).toBeDisabled();
    expect(await screen.findByText("数据行")).toBeInTheDocument();
    expect(
      await screen.findByText(/^请简要回答：What is the capital of France\?/, { selector: "td" }),
    ).toBeInTheDocument();
    const display = screen.getByLabelText("显示名");
    await user.clear(display);
    await user.type(display, "客服 FAQ v2");
    await user.click(button("保存修改"));

    await waitFor(() => expect(puts).toHaveLength(1));
    const body = puts[0].body as Record<string, unknown>;
    expect(body.revision).toBe(3);
    expect(body.display_name).toBe("客服 FAQ v2");
    expect(body.upload_id).toBeUndefined();
    expect(body.remove_files).toBeUndefined();
    expect((body.mapping as Record<string, unknown>).input).toEqual({ template: "请简要回答：{prompt}" });
    expect(body.scoring).toMatchObject({ extractor_id: "builtin:answer-is", scorer: "exact_or_contains" });
    expect(await screen.findByRole("heading", { name: "编辑基准：客服 FAQ v2" })).toBeInTheDocument();
  });

  it("marks files for removal and sends remove_files", async () => {
    const puts = spyRequests("put", "/benchmarks/faq");
    const { user } = renderRoute("/datasets/benchmarks/faq");
    await screen.findByRole("heading", { name: "编辑基准：客服 FAQ" });
    await user.click(await screen.findByLabelText("标记删除 faq.jsonl"));
    expect(screen.getByText(/标记删除的文件会在保存时移除/)).toBeInTheDocument();
    await user.click(screen.getByText("④ 校验与保存"));
    await user.click(await screen.findByText("保存修改"));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect((puts[0].body as Record<string, unknown>).remove_files).toEqual(["faq.jsonl"]);
  });

  it("shows the saved files' columns and previews pending file removals", async () => {
    const previews = spyRequests("post", "/benchmarks/preview");
    const { user } = renderRoute("/datasets/benchmarks/faq");
    await screen.findByRole("heading", { name: "编辑基准：客服 FAQ" });
    // GET /benchmarks/faq carries the columns of the saved files.
    expect(await screen.findByText("已保存文件的列")).toBeInTheDocument();
    for (const col of ["qid", "prompt", "gold", "topic", "must"])
      expect(screen.getAllByText(col, { selector: "code" }).length).toBeGreaterThan(0);

    await user.click(await screen.findByLabelText("标记删除 faq.jsonl"));
    await next(user);
    await waitFor(() =>
      expect(previews.some((p) => (p.body as Record<string, unknown>).remove_files !== undefined)).toBe(true),
    );
    const last = previews[previews.length - 1].body as Record<string, unknown>;
    expect(last).toMatchObject({ name: "faq", remove_files: ["faq.jsonl"] });
  });

  it("offers load-latest / overwrite on a revision conflict", async () => {
    const { user } = renderRoute("/datasets/benchmarks/faq?step=4");
    await screen.findByRole("heading", { name: "编辑基准：客服 FAQ" });
    failRoute("put", "/benchmarks/faq", 409, "studio.revision_conflict", {
      current: { name: "faq", revision: 7, display_name: "别人改的", description: "", kind: "qa" },
    });
    await user.click(await screen.findByText("保存修改"));
    expect((await screen.findAllByText("对象已被修改")).length).toBeGreaterThan(0);
    expect(screen.getByText("覆盖")).toBeInTheDocument();
    expect(screen.getByText("载入最新")).toBeInTheDocument();
  });

  it("shows an error alert with retry when the benchmark cannot be loaded", async () => {
    failRoute("get", "/benchmarks/ghost", 404, "studio.not_found");
    renderRoute("/datasets/benchmarks/ghost");
    expect(await screen.findByText("对象不存在或已被删除")).toBeInTheDocument();
    expect(screen.getByText("重试")).toBeInTheDocument();
  });

  it("explains how to convert a classic dataset", async () => {
    renderRoute("/datasets/benchmarks/new?legacy=my_mcq");
    expect(await screen.findByText("从原版数据集“my_mcq”转换")).toBeInTheDocument();
    expect(await screen.findByText(/\/data\/app\/evalscope\/datasets\/my_mcq/)).toBeInTheDocument();
    expect(screen.getByText("default_val.jsonl")).toBeInTheDocument();
  });
});
