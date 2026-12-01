import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { failRoute, renderRoute, spyRequests } from "./utils";

const TPL = "tp_3n8v1c0z7k";

function yamlEditor() {
  return screen.getByLabelText("TaskConfig YAML") as HTMLTextAreaElement;
}

describe("templates list", () => {
  it("lists templates and drafts, empty and error states", async () => {
    const { user, router } = renderRoute("/templates");
    expect(await screen.findByText("每周回归：Qwen 系列")).toBeInTheDocument();
    expect(screen.getByText("批量")).toBeInTheDocument();
    await user.click(screen.getByText("草稿"));
    await waitFor(() => expect(router.state.location.search).toBe("?kind=draft"));
    expect(await screen.findByText("Qwen3-0.6B 快速体检 (副本)")).toBeInTheDocument();
  });

  it("empty and error", async () => {
    db.templates = [];
    const first = renderRoute("/templates");
    expect(await screen.findByText("还没有模板")).toBeInTheDocument();
    first.unmount();
    failRoute("get", "/templates", 500, "studio.internal");
    renderRoute("/templates");
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
  });

  it("duplicates and deletes", async () => {
    const { user, router } = renderRoute("/templates");
    const row = (await screen.findByText("每周回归：Qwen 系列")).closest("tr") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: "删除" }));
    const pop = (await screen.findByText("确定删除？此操作不可撤销。")).closest(".ant-popover") as HTMLElement;
    await user.click(within(pop).getByRole("button", { name: "删除" }));
    await waitFor(() => expect(db.templates.find((x) => x.id === TPL)).toBeUndefined());
    await user.click(screen.getByText("草稿"));
    const draft = (await screen.findByText("Qwen3-0.6B 快速体检 (副本)")).closest("tr") as HTMLElement;
    await user.click(within(draft).getByRole("button", { name: "复制一份" }));
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/templates\/tp_/));
  });
});

describe("task spec editor", () => {
  it("YAML edits become overrides, the form shows and reverts them", async () => {
    const calls = spyRequests("post", "/validate-yaml");
    renderRoute(`/templates/${TPL}`);
    await screen.findByDisplayValue("每周回归：Qwen 系列");
    await waitFor(() => expect(yamlEditor().value).toContain("limit: 50"));
    fireEvent.focus(yamlEditor());
    fireEvent.change(yamlEditor(), { target: { value: yamlEditor().value.replace("limit: 50", "limit: 20") } });
    fireEvent.blur(yamlEditor());
    await waitFor(() => expect(calls).toHaveLength(1), { timeout: 5000 });
    expect((calls[0].body as { task_config_yaml: string }).task_config_yaml).toContain("limit: 20");
    // the limit field is now marked as overridden in YAML
    expect(await screen.findAllByText("已在 YAML 中覆盖")).toHaveLength(1);
    expect(screen.getByText("limit")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /撤销 YAML 对 每子集题量上限 的覆盖/ }));
    await waitFor(() => expect(screen.queryByText("已在 YAML 中覆盖")).not.toBeInTheDocument());
  });

  it("YAML syntax errors are marked in the editor and never touch the form", async () => {
    renderRoute(`/templates/${TPL}`);
    await screen.findByDisplayValue("每周回归：Qwen 系列");
    await waitFor(() => expect(yamlEditor().value).toContain("limit: 50"));
    fireEvent.change(yamlEditor(), { target: { value: "model: x\nlimit: [1,\n" } });
    expect(await screen.findByText("YAML 有错误（表单未改动）", undefined, { timeout: 5000 })).toBeInTheDocument();
    expect(screen.getByText(/YAML 语法错误（第 \d+ 行/)).toBeInTheDocument();
    expect(yamlEditor().dataset.markers).toMatch(/\d/);
    expect(screen.queryByText("已在 YAML 中覆盖")).not.toBeInTheDocument();
  });

  it("saves with the revision and handles a conflict by loading the latest", async () => {
    const calls = spyRequests("put", "/templates/:id");
    const { user } = renderRoute(`/templates/${TPL}`);
    const name = await screen.findByDisplayValue("每周回归：Qwen 系列");
    fireEvent.change(name, { target: { value: "回归 v2" } });
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toMatchObject({ kind: "template", name: "回归 v2", revision: 1 });
    expect(await screen.findByText("已保存")).toBeInTheDocument();
    // someone else saves meanwhile
    db.templates.find((x) => x.id === TPL)!.revision = 7;
    db.templates.find((x) => x.id === TPL)!.name = "别人改的名字";
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect((await screen.findAllByText("对象已被修改"))[0]).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "载入最新" }));
    expect(await screen.findByDisplayValue("别人改的名字")).toBeInTheDocument();
  });

  it("batch: 2 models × 1 suite creates 2 tasks in one request", async () => {
    const calls = spyRequests("post", "/tasks");
    const { user, router } = renderRoute(`/templates/${TPL}`);
    await screen.findByDisplayValue("每周回归：Qwen 系列");
    expect(await screen.findByText("1 个模型 × 1 组 = 1 个任务")).toBeInTheDocument();
    db.endpoints[0].models_cache!.models = ["gpt-4o-mini"];
    const models = screen.getByRole("combobox", { name: "模型" });
    await user.click(models);
    await waitFor(() => expect(document.querySelector('.ant-select-item-option[title="gpt-4o-mini"]')).not.toBeNull());
    await user.click(document.querySelector('.ant-select-item-option[title="gpt-4o-mini"]') as HTMLElement);
    expect(await screen.findByText("2 个模型 × 1 组 = 2 个任务")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "创建 2 个任务" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toMatchObject({
      start: true,
      batch: {
        models: [
          { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
          { source: "endpoint", endpoint_id: "ep_7k2m9q4x1a", model: "gpt-4o-mini" },
        ],
        suite_ids: ["builtin:quick-checkup"],
      },
    });
    await waitFor(() => expect(router.state.location.pathname).toBe("/tasks"));
    expect(router.state.location.search).toMatch(/^\?batch=bt-/);
  });

  it("creates a new template", async () => {
    const calls = spyRequests("post", "/templates");
    const { user, router } = renderRoute("/templates/new");
    await user.type(await screen.findByLabelText("模板名称"), "空白模板");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toMatchObject({ kind: "template", name: "空白模板", batch: null });
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/templates\/tp_/));
  });
});
