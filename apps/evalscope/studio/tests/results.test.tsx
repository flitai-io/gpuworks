import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { failRoute, renderRoute, stubGet } from "./utils";

const DONE = "st-20261021-110000-d0e1";

describe("results", () => {
  it("headline with the comparison to the previous run, score cards and chart", async () => {
    renderRoute(`/tasks/${DONE}/results`);
    expect(await screen.findByText(/在 3 个基准上平均 72\.4%/)).toBeInTheDocument();
    const prev = screen.getByRole("link", { name: /比该模型上次「快速体检」\+3\.1/ });
    expect(prev).toHaveAttribute("href", "/tasks/st-20261014-101500-9c3d/results");
    expect(screen.getByRole("img", { name: "分项得分" })).toHaveAttribute("data-series", "1");
    const arc = screen.getAllByText("ARC")[0].closest(".ant-card") as HTMLElement;
    expect(within(arc).getByText("81.0%")).toBeInTheDocument();
    expect(within(arc).getByText("排除 1")).toBeInTheDocument();
    // a diagnostic count shows as the number EvalScope reports, not as a percentage
    const gsm8k = screen.getAllByText("GSM8K")[0].closest(".ant-card") as HTMLElement;
    const count = within(gsm8k).getByText(/count_finish_reason_length/).parentElement as HTMLElement;
    expect(count).toHaveTextContent(/count_finish_reason_length \(诊断\):\s*3$/);
  });

  it("browses samples, filters wrong answers via the URL and expands a row", async () => {
    const { user, router } = renderRoute(`/tasks/${DONE}/results`);
    await screen.findByText(/在 3 个基准上平均/);
    expect(await screen.findByText("共 24 项")).toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "只看错题" }));
    await waitFor(() => expect(router.state.location.search).toContain("only_wrong=1"));
    expect(await screen.findByText("共 12 项")).toBeInTheDocument();
    const firstRow = document.querySelector("tr.studio-row-wrong") as HTMLElement;
    await user.click(firstRow);
    expect(await screen.findByText("The final number does not match the reference.")).toBeInTheDocument();
    expect(screen.getByText("裁判理由")).toBeInTheDocument();
    // export links carry the filters
    await user.hover(screen.getByText("导出 CSV"));
    const link = (await screen.findByText("当前筛选的样本")).closest("a") as HTMLElement;
    expect(link.getAttribute("href")).toBe(
      `/api/v1/studio/tasks/${DONE}/export.csv?what=samples&benchmark=builtin%3Agsm8k&only_wrong=1`,
    );
  });

  it("deep link ?only_wrong=1 from the overview opens with wrong answers only", async () => {
    renderRoute(`/tasks/${DONE}/results?only_wrong=1&benchmark=builtin:arc`);
    expect(await screen.findByText("共 12 项")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "只看错题" })).toBeChecked();
  });

  it("shows the source row of a custom benchmark sample", async () => {
    const t = db.tasks.find((x) => x.task_id === DONE)!;
    t.benchmarks = [{ ref: "custom:faq", dataset: "studio_faq", status: "completed", processed: 3, total: 3 }];
    const { user } = renderRoute(`/tasks/${DONE}/results`);
    await user.click(await screen.findByText(/Which is the largest planet/));
    expect(await screen.findByText("源数据行")).toBeInTheDocument();
    expect(screen.getByText(/"must": "Jupiter"/)).toBeInTheDocument();
  });

  it("pass/fail scores sent as booleans (HumanEval acc on r4) render as right/wrong", async () => {
    const row = (index: number, ok: boolean) => ({
      benchmark: "builtin:gsm8k",
      subset: "main",
      index,
      sample_id: String(index),
      input_messages: [{ role: "user", content: `question ${index}` }],
      output: "answer",
      extracted: null,
      reference: null,
      score: {
        main_name: "acc",
        main_value: ok,
        values: { acc: ok },
        status: "success",
        explanation: null,
        judge: null,
        metadata: {},
      },
      source_row: null,
      perf: null,
    });
    stubGet(`/tasks/${DONE}/samples`, {
      items: [row(0, true), row(1, false)],
      total: 2,
      page: 1,
      page_size: 20,
      subsets: ["main"],
    });
    renderRoute(`/tasks/${DONE}/results`);
    expect(await screen.findByText("question 0")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "正确" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "错误" })).toBeInTheDocument();
    expect(document.querySelectorAll("tr.studio-row-wrong")).toHaveLength(1);
  });

  it("running task without reports says results appear later", async () => {
    db.tasks.find((x) => x.task_id === "st-20261021-153500-c4d5")!.status = "running";
    renderRoute(`/tasks/st-20261021-153500-c4d5/results`);
    expect(await screen.findByText("第一个基准完成后这里显示结果")).toBeInTheDocument();
  });

  it("error state", async () => {
    failRoute("get", `/tasks/${DONE}/results`, 500, "studio.internal");
    renderRoute(`/tasks/${DONE}/results`);
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
  });

  it("explains result.no_reviews for a benchmark without reviews", async () => {
    failRoute("get", `/tasks/${DONE}/samples`, 404, "result.no_reviews");
    renderRoute(`/tasks/${DONE}/results`);
    expect(await screen.findByText("这个基准还没有评分结果，评分开始后这里会显示样本。")).toBeInTheDocument();
  });
});
