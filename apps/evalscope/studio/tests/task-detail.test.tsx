import { act, screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { afterEach, describe, expect, it, vi } from "vitest";
import { db } from "../src/mocks/db";
import { renderRoute, spyRequests } from "./utils";
import { server } from "./server";

const RUNNING = "st-20261021-153012-a1b2";
const INTERRUPTED = "st-20261021-140000-e6f7";
const FAILED = "st-20261020-090000-f2a3";

describe("task detail", () => {
  afterEach(() => vi.useRealTimers());

  it("shows a localized not-found error", async () => {
    renderRoute("/tasks/st-20260101-000000-0000");
    expect(await screen.findByText("对象不存在或已被删除")).toBeInTheDocument();
  });

  it("shows progress per benchmark and the stall / retry hints from the activity fields", async () => {
    const t = db.tasks.find((x) => x.task_id === RUNNING)!;
    t.activity = { idle_seconds: 150, timeout_retries: 2, loading_dataset: null };
    renderRoute(`/tasks/${RUNNING}`);
    expect(await screen.findByText("总进度")).toBeInTheDocument();
    expect(screen.getByText("42% · 63/150")).toBeInTheDocument();
    expect(screen.getByText("13/50")).toBeInTheDocument();
    expect(await screen.findByText("已 2 分钟没有样本完成（第 63/150 题）")).toBeInTheDocument();
    expect(screen.getByText("请求超时重试了 2 次")).toBeInTheDocument();
    expect(screen.getByText("已关闭思考（只与同设置结果比较）")).toBeInTheDocument();
  });

  it("polls progress every 2 s while running and stops after the task finishes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const polls: number[] = [];
    server.events.on("request:start", ({ request }) => {
      if (new URL(request.url).pathname.endsWith(`/tasks/${RUNNING}/progress`)) polls.push(Date.now());
    });
    renderRoute(`/tasks/${RUNNING}`);
    await screen.findByText("总进度");
    await waitFor(() => expect(polls.length).toBeGreaterThan(0));
    const n = polls.length;
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(polls.length).toBeGreaterThan(n));
    // the server reports completion → polling stops
    const t = db.tasks.find((x) => x.task_id === RUNNING)!;
    t.status = "completed";
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(document.querySelector('[data-status="completed"]')).not.toBeNull());
    const settled = polls.length;
    await act(() => vi.advanceTimersByTimeAsync(8000));
    expect(polls.length).toBe(settled);
  });

  it("shows the end when the detail poll sees it before the progress poll (no stale 'running')", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const t = db.tasks.find((x) => x.task_id === RUNNING)!;
    // The progress endpoint keeps answering the last running snapshot.
    const running = {
      task_id: RUNNING,
      status: "running",
      progress: t.progress,
      benchmarks: t.benchmarks,
      activity: t.activity,
      updated_at: "2026-10-21T15:31:00+08:00",
    };
    server.use(http.get("*/api/v1/studio/tasks/:id/progress", () => HttpResponse.json(running)));
    renderRoute(`/tasks/${RUNNING}`);
    await screen.findByText("总进度");
    await waitFor(() => expect(document.querySelector('[data-status="running"]')).not.toBeNull());
    t.status = "completed";
    // The detail's own 10 s poll answers "completed"; the progress poll then stops.
    await act(() => vi.advanceTimersByTimeAsync(10_500));
    await waitFor(() => expect(document.querySelector('[data-status="completed"]')).not.toBeNull());
    expect(document.querySelector('[data-status="running"]')).toBeNull();
  });

  it("moves from the progress tab to the results once the watched run completes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { router } = renderRoute(`/tasks/${RUNNING}`);
    await screen.findByText("总进度");
    await waitFor(() => expect(document.querySelector('[data-status="running"]')).not.toBeNull());
    expect(screen.getByRole("tab", { name: "进度" })).toHaveAttribute("aria-selected", "true");
    db.tasks.find((x) => x.task_id === RUNNING)!.status = "completed";
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(screen.getByRole("tab", { name: "结果" })).toHaveAttribute("aria-selected", "true"));
    expect(router.state.location.search).toBe("?tab=results");
  });

  it("stays on the progress tab the user picked and offers the results from a banner", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { user, router } = renderRoute(`/tasks/${RUNNING}`);
    await screen.findByText("总进度");
    expect(screen.queryByText("评测已完成")).toBeNull();
    await user.click(screen.getByRole("tab", { name: "日志" }));
    await user.click(screen.getByRole("tab", { name: "进度" }));
    db.tasks.find((x) => x.task_id === RUNNING)!.status = "completed";
    await act(() => vi.advanceTimersByTimeAsync(2100));
    expect(await screen.findByText("评测已完成")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "进度" })).toHaveAttribute("aria-selected", "true");
    await user.click(screen.getByRole("button", { name: "查看结果" }));
    await waitFor(() => expect(router.state.location.search).toBe("?tab=results"));
  });

  it("does not jump away when an already completed task is opened; the banner points to the results", async () => {
    const { router } = renderRoute("/tasks/st-20261021-120000-b8c9");
    expect(await screen.findByText("评测已完成")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "查看结果" })).toBeInTheDocument();
    expect(router.state.location.search).toBe("");
  });

  it("a failed task's progress tab points to the log as the next step", async () => {
    const { user } = renderRoute(`/tasks/${FAILED}`);
    expect(await screen.findByText("下一步")).toBeInTheDocument();
    expect(screen.queryByText("评测已完成")).toBeNull();
    await user.click(screen.getByRole("button", { name: "查看日志" }));
    expect(await screen.findByRole("log", { name: "任务日志" })).toBeInTheDocument();
  });

  it("the title reads the status without the icon's name", async () => {
    renderRoute(`/tasks/${RUNNING}`);
    const heading = await screen.findByRole("heading", { level: 4 });
    await waitFor(() => expect(heading).toHaveAccessibleName("Qwen3-0.6B 快速体检 运行中"));
  });

  it("log tab: tail, search highlight, refresh", async () => {
    const { user } = renderRoute(`/tasks/${RUNNING}?tab=log`);
    const log = await screen.findByRole("log", { name: "任务日志" });
    expect(within(log).getByText(/Loading dataset gsm8k/)).toBeInTheDocument();
    expect(screen.getByText("第 1–135 行，共 135 行")).toBeInTheDocument();
    await user.type(screen.getByLabelText("在日志中搜索"), "timed out");
    expect(screen.getByText("1 行匹配")).toBeInTheDocument();
    expect(log.querySelector("mark")).toHaveTextContent("timed out");
  });

  it("resumes an interrupted task, optionally re-scoring only", async () => {
    const calls = spyRequests("post", "/tasks/:id/resume");
    const { user } = renderRoute(`/tasks/${INTERRUPTED}`);
    expect(await screen.findByText("任务因服务重启而中断")).toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "只重新评分（不重新请求模型）" }));
    expect(screen.getByText(/会改变评测口径/)).toBeInTheDocument();
    const panel = screen.getByText("任务因服务重启而中断").closest(".ant-alert") as HTMLElement;
    await user.click(within(panel).getByRole("button", { name: "续跑" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toEqual({ api_keys: {}, rerun_review: true });
    expect(await screen.findByText("已加入队列，将从中断处继续")).toBeInTheDocument();
  });

  it("asks for the per-run key up front: the summary names the endpoint", async () => {
    const calls = spyRequests("post", "/tasks/:id/resume");
    const { user } = renderRoute(`/tasks/${FAILED}`);
    expect(await screen.findByText("任务失败")).toBeInTheDocument();
    expect(screen.getByText("认证失败（401/403），请检查 API Key")).toBeInTheDocument();
    expect(screen.getByText(/续跑时需要重新提供 key/)).toBeInTheDocument();
    const panel = screen.getByText("任务失败").closest(".ant-alert") as HTMLElement;
    await user.click(within(panel).getByRole("button", { name: "续跑" }));
    const input = await screen.findByLabelText("DeepSeek 的 API Key");
    await user.type(input, "sk-new{Enter}");
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toEqual({ api_keys: { ep_9d3f0w2k5p: "sk-new" }, rerun_review: false });
  });

  it("still asks when the server wants a key the summary did not name", async () => {
    const t = db.tasks.find((x) => x.task_id === FAILED)!;
    t.api_key_endpoint_ids = [];
    t.needs_api_key = false;
    const calls = spyRequests("post", "/tasks/:id/resume");
    const { user } = renderRoute(`/tasks/${FAILED}`);
    const panel = (await screen.findByText("任务失败")).closest(".ant-alert") as HTMLElement;
    await user.click(within(panel).getByRole("button", { name: "续跑" }));
    const input = await screen.findByLabelText("DeepSeek 的 API Key");
    await user.type(input, "sk-new{Enter}");
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[0].body).toEqual({ api_keys: {}, rerun_review: false });
    expect(calls[1].body).toEqual({ api_keys: { ep_9d3f0w2k5p: "sk-new" }, rerun_review: false });
  });

  it("config tab shows the compiled YAML and library drift", async () => {
    const t = db.tasks.find((x) => x.task_id === RUNNING)!;
    t.library_drift = [{ kind: "scorer", id: "exact_or_contains", snapshot_revision: 3, current_revision: 4 }];
    renderRoute(`/tasks/${RUNNING}?tab=config`);
    expect(await screen.findByText("库对象已更新，重跑会使用新版本")).toBeInTheDocument();
    expect(screen.getByText("评分函数 exact_or_contains：任务用的是 r3，当前是 r4")).toBeInTheDocument();
    expect((screen.getByLabelText("TaskConfig（编译结果，不含密钥）") as HTMLTextAreaElement).value).toContain(
      "enable_thinking: false",
    );
  });

  it("clone as draft navigates to the template editor", async () => {
    const { user, router } = renderRoute(`/tasks/${RUNNING}`);
    await screen.findByText("总进度");
    await user.click(screen.getByRole("button", { name: "克隆为草稿" }));
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/templates\/tp_/));
  });
});
