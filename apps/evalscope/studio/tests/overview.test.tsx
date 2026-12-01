import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { failRoute, hangRoute, renderRoute, spyRequests } from "./utils";

describe("overview", () => {
  it("shows a skeleton while loading", async () => {
    hangRoute("get", "/tasks");
    renderRoute("/");
    expect(await screen.findByRole("status", { name: "加载中" })).toBeInTheDocument();
  });

  it("shows the first-run guide when there are no tasks", async () => {
    db.tasks = [];
    const { user, router } = renderRoute("/");
    expect(await screen.findByText("欢迎使用 Eval Studio")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "开始第一次评测" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/new"));
  });

  it("shows an error with retry", async () => {
    failRoute("get", "/tasks", 500, "studio.internal");
    renderRoute("/");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("服务端内部错误，请查看服务日志");
    expect(within(alert).getByRole("button", { name: "重试" })).toBeInTheDocument();
  });

  it("lists active tasks, platform models with their last score and recent results", async () => {
    renderRoute("/");
    expect(await screen.findByText("运行中与排队")).toBeInTheDocument();
    // running task with progress, queued task with its position
    expect(screen.getAllByText("Qwen3-0.6B 快速体检").length).toBeGreaterThan(0);
    expect(screen.getByText("#1")).toBeInTheDocument();
    // status tags carry no icon name for screen readers ("运行中", not "sync 运行中")
    expect(document.querySelectorAll("[data-status]").length).toBeGreaterThan(0);
    expect(document.querySelectorAll('[data-status] [role="img"]:not([aria-hidden="true"])')).toHaveLength(0);
    // platform model card: latest quick check-up 72.4% and delta vs the previous run (69.3%)
    const models = screen.getByText("平台模型").closest(".ant-card") as HTMLElement;
    expect(within(models).getByText("Qwen/Qwen3-0.6B-3a8f")).toBeInTheDocument();
    expect(within(models).getByText(/72\.4%/)).toBeInTheDocument();
    expect(within(models).getByText(/↑3\.1/)).toBeInTheDocument();
    expect(within(models).getByText("还没有评测过")).toBeInTheDocument();
    // recent completed table
    const recent = screen.getByText("最近完成").closest(".ant-card") as HTMLElement;
    expect(within(recent).getAllByRole("link", { name: "看错题" })[0]).toHaveAttribute(
      "href",
      expect.stringContaining("only_wrong=1"),
    );
  });

  it("redirects the platform deep link ?model= to the wizard", async () => {
    const { router } = renderRoute("/?model=Qwen%2FQwen3-0.6B-3a8f&lang=zh");
    await waitFor(() => expect(router.state.location.pathname).toBe("/new"));
    expect(router.state.location.search).toContain("model=Qwen%2FQwen3-0.6B-3a8f");
  });

  it("offers resume-all for interrupted tasks and asks for per-run keys", async () => {
    // make the interrupted task depend on a per-run endpoint
    const tsk = db.tasks.find((x) => x.status === "interrupted")!;
    tsk.model = { source: "endpoint", endpoint_id: "ep_9d3f0w2k5p", model: "deepseek-chat" };
    tsk.needs_api_key = true;
    const calls = spyRequests("post", "/tasks/actions");
    const { user } = renderRoute("/");
    const banner = await screen.findByText("1 个任务因服务重启而中断");
    await user.click(within(banner.closest(".ant-alert") as HTMLElement).getByRole("button", { name: "全部续跑" }));
    const dialog = await screen.findByRole("dialog", { name: "需要 API Key" });
    await user.type(within(dialog).getByLabelText("DeepSeek 的 API Key"), "sk-run");
    await user.click(within(dialog).getByRole("button", { name: "继续" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1].body).toEqual({ action: "resume", task_ids: [tsk.task_id], api_keys: { ep_9d3f0w2k5p: "sk-run" } });
    expect(calls[1].headers.get("X-Studio-Client")).toBe("1");
    await waitFor(() => expect(db.tasks.find((x) => x.task_id === tsk.task_id)!.status).toBe("queued"));
  });
});
