import { act, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { db } from "../src/mocks/db";
import { failRoute, hangRoute, renderRoute, spyRequests } from "./utils";
import { server } from "./server";

function rowOf(text: string) {
  return screen.getAllByText(text)[0].closest("tr") as HTMLElement;
}

describe("task list", () => {
  afterEach(() => vi.useRealTimers());

  it("loading, error and empty states", async () => {
    hangRoute("get", "/tasks");
    const first = renderRoute("/tasks");
    expect(await screen.findAllByRole("status", { name: "加载中" })).not.toHaveLength(0);
    first.unmount();

    server.resetHandlers();
    failRoute("get", "/tasks", 500, "studio.internal");
    const second = renderRoute("/tasks");
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
    second.unmount();

    server.resetHandlers();
    db.tasks = [];
    renderRoute("/tasks");
    expect(await screen.findByText("还没有评测任务")).toBeInTheDocument();
  });

  it("shows status tabs with counts and filters by tab via the URL", async () => {
    const { user, router } = renderRoute("/tasks");
    expect(await screen.findByText("全部 7")).toBeInTheDocument();
    expect(screen.getByText("已完成 3")).toBeInTheDocument();
    expect(screen.getByText("已中断 1")).toBeInTheDocument();
    await user.click(screen.getByText("已完成 3"));
    await waitFor(() => expect(router.state.location.search).toBe("?status=completed"));
    await waitFor(() => expect(screen.queryByText("gpt-4o-mini 中文能力")).not.toBeInTheDocument());
    expect(screen.getByText("gpt-4o-mini 快速体检")).toBeInTheDocument();
    // completed rows show the primary score, queued rows the queue position
    expect(within(rowOf("gpt-4o-mini 快速体检")).getByText("88.0%")).toBeInTheDocument();
  });

  it("status tags read as their text: the icons are hidden from screen readers", async () => {
    renderRoute("/tasks");
    await screen.findByText("全部 7");
    const tags = document.querySelectorAll("[data-status]");
    expect(tags.length).toBeGreaterThan(5);
    expect(document.querySelectorAll('[data-status] [role="img"]:not([aria-hidden="true"])')).toHaveLength(0);
    const running = rowOf("Qwen3-0.6B 快速体检").querySelector('[data-status="running"]')!;
    expect(running.closest("td")).toHaveAccessibleName(/^Qwen3-0\.6B 快速体检 运行中/);
  });

  it("filters with the search box (Enter) and offers to clear filters", async () => {
    const { user, router } = renderRoute("/tasks");
    await screen.findByText("全部 7");
    await user.type(screen.getByLabelText("搜索名称、模型、基准"), "no-such-task{Enter}");
    await waitFor(() => expect(router.state.location.search).toContain("q=no-such-task"));
    expect(await screen.findByText("没有符合筛选条件的任务")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "清除筛选" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
  });

  it("stops a running task from its row", async () => {
    const calls = spyRequests("post", "/tasks/:id/stop");
    const { user } = renderRoute("/tasks");
    await screen.findByText("全部 7");
    const row = rowOf("Qwen3-0.6B 快速体检");
    await user.click(within(row).getByRole("button", { name: "停止" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].url).toContain("/tasks/st-20261021-153012-a1b2/stop");
    expect(await screen.findByText("正在停止")).toBeInTheDocument();
  });

  it("bulk actions report per-task failures; compare needs completed tasks", async () => {
    const { user, router } = renderRoute("/tasks");
    await screen.findByText("全部 7");
    const running = rowOf("Qwen3-0.6B 快速体检");
    const failed = rowOf("DeepSeek 客服 FAQ");
    await user.click(within(running).getByRole("checkbox"));
    await user.click(within(failed).getByRole("checkbox"));
    expect(screen.getByText("已选 2 项：")).toBeInTheDocument();
    const bar = screen.getByRole("toolbar", { name: "批量操作" });
    expect(within(bar).getByRole("button", { name: "对比" })).toBeDisabled();
    await user.click(within(bar).getByRole("button", { name: "删除" }));
    const pop = (await screen.findByText("删除选中的 2 个任务？任务目录会一起删除。")).closest(
      ".ant-popover",
    ) as HTMLElement;
    await user.click(within(pop).getByRole("button", { name: "删除" }));
    expect(await screen.findByText("部分任务未能处理")).toBeInTheDocument();
    expect(screen.getByText("任务仍在运行，先停止再删除")).toBeInTheDocument();
    expect(db.tasks.find((x) => x.task_id === "st-20261020-090000-f2a3")).toBeUndefined();

    const modal = screen.getByText("部分任务未能处理").closest(".ant-modal") as HTMLElement;
    await user.click(within(modal).getByRole("button", { name: "确定" }));
    await user.click(screen.getByText("已完成 3"));
    await waitFor(() => expect(router.state.location.search).toBe("?status=completed"));
    await user.click(within(rowOf("gpt-4o-mini 快速体检")).getByRole("checkbox"));
    await user.click(
      within(screen.getAllByText("Qwen3-0.6B 快速体检")[0].closest("tr") as HTMLElement).getByRole("checkbox"),
    );
    await user.click(within(screen.getByRole("toolbar", { name: "批量操作" })).getByRole("button", { name: "对比" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/compare"));
    expect(router.state.location.search).toMatch(/^\?tasks=st-/);
  });

  it("bulk resume asks for the per-run keys the selected summaries name, once, before resuming", async () => {
    const calls = spyRequests("post", "/tasks/actions");
    const { user } = renderRoute("/tasks");
    await screen.findByText("全部 7");
    await user.click(within(rowOf("DeepSeek 客服 FAQ")).getByRole("checkbox"));
    await user.click(within(screen.getByRole("toolbar", { name: "批量操作" })).getByRole("button", { name: "续跑" }));
    const input = await screen.findByLabelText("DeepSeek 的 API Key");
    await user.type(input, "sk-bulk{Enter}");
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toEqual({
      action: "resume",
      task_ids: ["st-20261020-090000-f2a3"],
      api_keys: { ep_9d3f0w2k5p: "sk-bulk" },
    });
  });

  it("polls only while the page has active tasks", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const seen: string[] = [];
    server.events.on("request:start", ({ request }) => {
      const u = new URL(request.url);
      if (u.pathname.endsWith("/tasks") && u.searchParams.get("page_size") === "20") seen.push(u.search);
    });
    const active = renderRoute("/tasks");
    await screen.findByText("全部 7");
    const before = seen.length;
    await act(() => vi.advanceTimersByTimeAsync(3500));
    await waitFor(() => expect(seen.length).toBeGreaterThan(before));
    active.unmount();

    seen.length = 0;
    renderRoute("/tasks?status=completed");
    await screen.findByText("gpt-4o-mini 快速体检");
    const settled = seen.length;
    await act(() => vi.advanceTimersByTimeAsync(10000));
    expect(seen.length).toBe(settled);
  });
});
