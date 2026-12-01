import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { CompareResponse } from "../src/api/types";
import { failRoute, findLoading, hangRoute, renderRoute, stubGet } from "./utils";

const QWEN = "st-20261021-110000-d0e1";
const GPT = "st-20261021-120000-b8c9";
const OLD = "st-20261014-101500-9c3d";
const TWO = `/compare?tasks=${QWEN},${GPT}`;

type User = ReturnType<typeof renderRoute>["user"];

const when = "2026-10-21T12:00:00+08:00";

/** A literal compare response with `n` tasks and the given per-benchmark scores. */
function compareOf(
  n: number,
  rows: { ref: string; name: string; scores: (number | null)[]; kind?: string }[],
  warnings: CompareResponse["warnings"] = [],
): CompareResponse {
  const tasks = Array.from({ length: n }, (_, i) => ({
    task_id: `st-fake-${i}`,
    name: `任务${i}`,
    model_label: `model-${i}`,
    status: "completed" as const,
    created_at: when,
  }));
  return {
    tasks,
    rows: rows.map((r) => {
      const cells = tasks.map((tk, i) => ({
        task_id: tk.task_id,
        score: r.scores[i] ?? null,
        num: 10,
        best: false,
      }));
      return {
        ref: r.ref,
        pretty_name: r.name,
        metric: "accuracy",
        display_kind: r.kind ?? "percent",
        direction: "higher_is_better" as const,
        cells,
        subsets: [],
      };
    }),
    summary: tasks.map((tk) => ({ task_id: tk.task_id, mean_primary: null, benchmarks: 0 })),
    warnings,
  };
}

const fakeIds = (n: number) => Array.from({ length: n }, (_, i) => `st-fake-${i}`).join(",");

/** The matrix row of a benchmark (the same label also shows in the per-sample benchmark select). */
async function matrixRow(name: string) {
  const els = await screen.findAllByText(name);
  const cell = els.find((e) => e.closest("td"));
  if (!cell) throw new Error(`no matrix cell for ${name}`);
  return cell.closest("tr") as HTMLElement;
}

async function pickDiff(user: User, label: string) {
  await user.click(screen.getByRole("combobox", { name: "筛选" }));
  await user.click(await screen.findByTitle(label));
}

describe("ComparePage states", () => {
  it("guides to pick tasks when fewer than two are selected", async () => {
    renderRoute("/compare");
    expect(await screen.findByText("选择至少 2 个已完成的任务开始对比")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "导出 CSV" })).not.toBeInTheDocument();
  });

  it("keeps the guidance with a single task and still names it", async () => {
    renderRoute(`/compare?tasks=${QWEN}`);
    expect(await screen.findByText("选择至少 2 个已完成的任务开始对比")).toBeInTheDocument();
    expect(await screen.findByText("Qwen3-0.6B 快速体检 · Qwen/Qwen3-0.6B-3a8f")).toBeInTheDocument();
  });

  it("shows a skeleton while the comparison loads", async () => {
    hangRoute("get", "/compare");
    renderRoute(TWO);
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the localized error and retries", async () => {
    failRoute("get", "/compare", 400, "result.too_many_tasks");
    const { user } = renderRoute(TWO);
    expect(await screen.findByText("最多对比 8 个任务")).toBeInTheDocument();
    stubGet("/compare", compareOf(2, [{ ref: "builtin:gsm8k", name: "GSM8K", scores: [0.5, 0.9] }]));
    await user.click(screen.getByRole("button", { name: "重试" }));
    expect(await matrixRow("GSM8K")).toBeInTheDocument();
  });
});

describe("ComparePage matrix", () => {
  it("renders the benchmark matrix with best marks, subsets and the average row", async () => {
    const { user } = renderRoute(TWO);
    const gsm = await matrixRow("GSM8K");
    const table = gsm.closest("table") as HTMLElement;
    const head = within(table)
      .getAllByRole("columnheader")
      .map((h) => h.textContent);
    expect(head.some((h) => h?.includes("Qwen3-0.6B 快速体检") && h.includes("Qwen/Qwen3-0.6B-3a8f"))).toBe(true);
    expect(head.some((h) => h?.includes("gpt-4o-mini 快速体检") && h.includes("gpt-4o-mini · OpenAI 官方"))).toBe(true);

    // GSM8K: Qwen 50.0%, gpt-4o-mini 92.0% ★
    const cells = within(gsm).getAllByRole("cell");
    expect(cells[1]).toHaveTextContent("50.0%");
    expect(cells[1]).not.toHaveTextContent("★");
    expect(cells[2]).toHaveTextContent("92.0%");
    expect(within(cells[2]).getByRole("img", { name: "最佳" })).toBeInTheDocument();
    // ARC: Qwen 81.0% ★
    const arc = within(table).getByText("ARC").closest("tr") as HTMLElement;
    expect(within(within(arc).getAllByRole("cell")[1]).getByRole("img", { name: "最佳" })).toHaveTextContent("★");
    expect(within(arc).getAllByRole("cell")[2]).toHaveTextContent("78.0%");

    // Average row.
    const mean = within(table).getByText("平均分").closest("tr") as HTMLElement;
    expect(within(mean).getAllByRole("cell")[1]).toHaveTextContent("72.4%");
    expect(within(mean).getAllByRole("cell")[2]).toHaveTextContent("88.0%");

    // Subset rows expand.
    expect(within(table).queryByText("main")).not.toBeInTheDocument();
    await user.click(within(gsm).getByRole("button", { name: /展开行/ }));
    expect(await within(table).findByText("main")).toBeInTheDocument();
  });

  it("shows — when a task lacks a benchmark and flags the lack of any common benchmark", async () => {
    stubGet(
      "/compare",
      compareOf(2, [
        { ref: "builtin:gsm8k", name: "GSM8K", scores: [0.5, null] },
        { ref: "builtin:arc", name: "ARC", scores: [null, 0.7] },
      ]),
    );
    renderRoute(`/compare?tasks=${fakeIds(2)}`);
    const gsm = await matrixRow("GSM8K");
    expect(within(gsm).getAllByRole("cell")[2]).toHaveTextContent("—");
    expect(screen.getByText("无共同基准")).toBeInTheDocument();
  });

  it("says no common benchmark when there are no rows at all", async () => {
    stubGet("/compare", compareOf(2, []));
    renderRoute(`/compare?tasks=${fakeIds(2)}`);
    expect(await screen.findByText("无共同基准")).toBeInTheDocument();
    expect(screen.getByText("所选任务没有任何可比较的基准结果。")).toBeInTheDocument();
  });

  it("shows the server's backend warning with localized wording", async () => {
    stubGet(
      "/compare",
      compareOf(
        2,
        [{ ref: "builtin:gsm8k", name: "GSM8K", scores: [0.5, 0.9] }],
        [
          {
            code: "result.config_differs",
            message: "limit differs",
            params: { fields: ["params.limit", "params.max_tokens"] },
          },
          { code: "spec.judge_templates_differ", message: "judge templates differ" },
        ],
      ),
    );
    renderRoute(`/compare?tasks=${fakeIds(2)}`);
    expect(
      await screen.findByText("所选任务的评测参数不同（params.limit, params.max_tokens），口径不一致"),
    ).toBeInTheDocument();
    expect(screen.getByText("所选任务使用了不同的裁判模板，裁判得分口径不一致")).toBeInTheDocument();
  });

  it("links the CSV export for the selected tasks", async () => {
    renderRoute(TWO);
    const link = await screen.findByRole("link", { name: "导出 CSV" });
    expect(link).toHaveAttribute("download");
    const url = new URL(link.getAttribute("href") ?? "", "http://x");
    expect(url.pathname).toBe("/api/v1/studio/compare/export.csv");
    expect(url.searchParams.get("tasks")).toBe(`${QWEN},${GPT}`);
  });
});

describe("ComparePage chart", () => {
  it("switches between bar and radar", async () => {
    const { user } = renderRoute(TWO);
    const bar = await screen.findByRole("img", { name: "各任务在各基准上的得分柱状图" });
    expect(bar).toHaveAttribute("data-chart", "bar");
    expect(bar).toHaveAttribute("data-series", "2");
    await user.click(screen.getByText("雷达图"));
    const radar = await screen.findByRole("img", { name: "各任务在各基准上的得分雷达图" });
    expect(radar).toHaveAttribute("data-chart", "radar");
    expect(radar).toHaveAttribute("data-series", "2");
  });

  it("disables radar below three benchmarks and says why", async () => {
    stubGet(
      "/compare",
      compareOf(2, [
        { ref: "builtin:gsm8k", name: "GSM8K", scores: [0.5, 0.9] },
        { ref: "builtin:arc", name: "ARC", scores: [0.6, 0.7] },
      ]),
    );
    renderRoute(`/compare?tasks=${fakeIds(2)}`);
    expect(await screen.findByRole("radio", { name: "雷达图" })).toBeDisabled();
    expect(screen.getByText("雷达图至少需要 3 个基准")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "各任务在各基准上的得分柱状图" })).toHaveAttribute("data-chart", "bar");
  });
});

describe("ComparePage per-sample differences", () => {
  it("lists samples per task and filters to differing results", async () => {
    const { user } = renderRoute(TWO);
    expect(await screen.findByText("共 24 项")).toBeInTheDocument();
    expect(screen.getAllByText(/James decides to run 3 sprints/).length).toBeGreaterThan(0);
    expect(screen.getAllByRole("img", { name: "正确" }).length).toBeGreaterThan(0);
    expect(screen.getAllByRole("img", { name: "错误" }).length).toBeGreaterThan(0);

    await pickDiff(user, "结果不同");
    expect(await screen.findByText("共 11 项")).toBeInTheDocument();
    // Every remaining row has one ✓ and one ✗.
    const rows = screen
      .getAllByRole("row")
      .filter((r) => within(r).queryAllByRole("img", { name: /^(正确|错误)$/ }).length > 0);
    expect(rows).toHaveLength(11);
    for (const r of rows) {
      expect(within(r).getAllByRole("img", { name: "正确" })).toHaveLength(1);
      expect(within(r).getAllByRole("img", { name: "错误" })).toHaveLength(1);
    }

    await pickDiff(user, "都错");
    expect(await screen.findByText("共 2 项")).toBeInTheDocument();
  });

  it("pages through the samples", async () => {
    const { user } = renderRoute(TWO);
    expect(await screen.findByText("共 24 项")).toBeInTheDocument();
    await user.click(screen.getAllByTitle("2").find((e) => e.tagName === "LI") as HTMLElement);
    await waitFor(() => expect(screen.getByText("23")).toBeInTheDocument());
  });

  it("follows the benchmark choice into the URL", async () => {
    const { user, router } = renderRoute(TWO);
    expect(await screen.findByText("共 24 项")).toBeInTheDocument();
    await user.click(screen.getByRole("combobox", { name: "基准" }));
    await user.click(await screen.findByTitle("ARC"));
    await waitFor(() => expect(router.state.location.search).toContain("benchmark=builtin%3Aarc"));
    expect(router.state.location.search).toContain(`tasks=${QWEN}%2C${GPT}`);
  });

  it("only supports two to four tasks", async () => {
    stubGet("/compare", compareOf(5, [{ ref: "builtin:gsm8k", name: "GSM8K", scores: [0.1, 0.2, 0.3, 0.4, 0.5] }]));
    renderRoute(`/compare?tasks=${fakeIds(5)}`);
    expect(await screen.findByText("逐样本差异只支持 2–4 个任务，请调整所选任务。")).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "筛选" })).not.toBeInTheDocument();
  });

  it("shows the error from the samples endpoint", async () => {
    failRoute("get", "/compare/samples", 404, "studio.not_found");
    renderRoute(TWO);
    expect(await screen.findByText("对象不存在或已被删除")).toBeInTheDocument();
  });
});

describe("TaskMultiPicker", () => {
  it("adds a completed task through search and syncs the URL", async () => {
    const { user, router } = renderRoute(TWO);
    await matrixRow("GSM8K");
    await user.click(screen.getByRole("combobox", { name: "添加任务" }));
    await user.click(await screen.findByTitle(OLD));
    await waitFor(() => expect(router.state.location.search).toContain(OLD));
    // The third column (the older Qwen run: GSM8K 48.0%) appears once the comparison reloads.
    await waitFor(async () => {
      const row = await matrixRow("GSM8K");
      expect(within(row).getAllByRole("cell")).toHaveLength(4);
      expect(within(row).getAllByRole("cell")[3]).toHaveTextContent("48.0%");
    });
  });

  it("removes a task with the keyboard and falls back to the guidance below two", async () => {
    const { user, router } = renderRoute(TWO);
    const remove = await screen.findByRole("button", { name: /^移除 Qwen3-0.6B 快速体检/ });
    remove.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(router.state.location.search).toBe(`?tasks=${GPT}`));
    expect(await screen.findByText("选择至少 2 个已完成的任务开始对比")).toBeInTheDocument();
  });

  it("selects every completed task of a batch", async () => {
    const mk = (i: number) => ({
      task_id: `st-b-${i}`,
      name: `批次任务${i}`,
      batch_id: "bt-demo",
      status: "completed",
      model: { source: "platform", model: "m" },
      model_label: "m",
      created_at: when,
    });
    stubGet("/tasks", { items: [mk(1), mk(2), mk(3)], page: 1, page_size: 50, total: 3, counts: {} });
    const { user, router } = renderRoute("/compare");
    await user.click(await screen.findByRole("combobox", { name: "批次 ID" }));
    await user.paste("bt-demo");
    await user.click(screen.getByRole("button", { name: "按批次全选" }));
    await waitFor(() => expect(decodeURIComponent(router.state.location.search)).toBe("?tasks=st-b-1,st-b-2,st-b-3"));
  });

  it("explains an empty batch", async () => {
    stubGet("/tasks", { items: [], page: 1, page_size: 50, total: 0, counts: {} });
    const { user, router } = renderRoute("/compare");
    await user.click(await screen.findByRole("combobox", { name: "批次 ID" }));
    await user.paste("bt-none");
    await user.click(screen.getByRole("button", { name: "按批次全选" }));
    expect(await screen.findByText("批次 bt-none 里没有已完成的任务")).toBeInTheDocument();
    expect(router.state.location.search).toBe("");
  });

  it("stops at eight tasks", async () => {
    failRoute("get", "/compare", 400, "result.too_many_tasks");
    renderRoute(`/compare?tasks=${fakeIds(8)}`);
    expect(await screen.findByText("已选满 8 个任务，先移除再添加")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "添加任务" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "按批次全选" })).toBeDisabled();
  });
});
