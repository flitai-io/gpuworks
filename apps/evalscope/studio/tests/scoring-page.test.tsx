import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { failRoute, findLoading, hangRoute, renderRoute, stubGet } from "./utils";

/** The "删除" button of the open Popconfirm (cheaper than a role query on the whole page). */
const confirmDelete = () => screen.findByText("删除", { selector: ".ant-popconfirm-buttons span" });

describe("ScoringPage tabs", () => {
  it("opens on the metrics tab and keeps the active tab in the URL", async () => {
    const { router, user } = renderRoute("/scoring");
    expect(await screen.findByText("抽取结果与参考答案完全一致记 1")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "内置指标", selected: true })).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "裁判模板" }));
    await waitFor(() => expect(router.state.location.search).toBe("?tab=judges"));
    expect(await screen.findByText("0–10 分质量评分")).toBeInTheDocument();
  });

  it("restores the tab from ?tab= and ignores unknown values", async () => {
    renderRoute("/scoring?tab=scorers");
    expect(await screen.findByRole("link", { name: "exact_or_contains" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Python 评分函数", selected: true })).toBeInTheDocument();
  });

  it("falls back to the metrics tab for an unknown ?tab=", async () => {
    renderRoute("/scoring?tab=nope");
    expect(await screen.findByRole("tab", { name: "内置指标", selected: true })).toBeInTheDocument();
  });

  it("switches tabs with the keyboard", async () => {
    const { router, user } = renderRoute("/scoring");
    await screen.findByText("抽取结果与参考答案完全一致记 1");
    screen.getByRole("tab", { name: "内置指标" }).focus();
    await user.keyboard("{ArrowRight}");
    await waitFor(() => expect(screen.getByRole("tab", { name: /答案抽取/ })).toHaveFocus());
    await user.keyboard("{Enter}");
    await waitFor(() => expect(router.state.location.search).toBe("?tab=extractors"));
  });
});

describe("metrics tab", () => {
  it("shows a loading skeleton", async () => {
    hangRoute("get", "/catalog/metrics");
    renderRoute("/scoring");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows an error with retry", async () => {
    failRoute("get", "/catalog/metrics", 500, "studio.internal");
    const { user } = renderRoute("/scoring");
    expect(await screen.findByRole("alert")).toHaveTextContent("服务端内部错误，请查看服务日志");
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "重试" }));
  });

  it("shows an empty state", async () => {
    stubGet("/catalog/metrics", { items: [], report_names: [] });
    renderRoute("/scoring");
    expect(await screen.findByText("没有可用的内置指标")).toBeInTheDocument();
  });

  it("lists metrics with direction, applicable types and the report names", async () => {
    renderRoute("/scoring");
    const table = await screen.findByRole("table");
    const accuracy = within(table).getByRole("row", { name: /accuracy/ });
    expect(within(accuracy).getByText("acc")).toBeInTheDocument();
    expect(within(accuracy).getByText("0 – 1")).toBeInTheDocument();
    expect(within(accuracy).getByText("越高越好")).toBeInTheDocument();
    expect(within(accuracy).getByText("问答（qa）")).toBeInTheDocument();
    expect(within(accuracy).getByText("选择题（mcq）")).toBeInTheDocument();
    expect(within(accuracy).getByText("allow_inclusion=false")).toBeInTheDocument();
    expect(within(table).getByRole("row", { name: /BLEU/ })).toHaveTextContent("n-gram 重合度");
    const names = screen.getByLabelText("可选的报告指标");
    expect(within(names).getByText("judge_score")).toBeInTheDocument();
    expect(within(names).getByText("f1")).toBeInTheDocument();
  });
});

describe("extractors tab", () => {
  it("shows loading", async () => {
    hangRoute("get", "/extractors");
    renderRoute("/scoring?tab=extractors");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows an error with retry", async () => {
    failRoute("get", "/extractors", 500, "studio.internal");
    renderRoute("/scoring?tab=extractors");
    expect(await screen.findByRole("alert")).toHaveTextContent("服务端内部错误，请查看服务日志");
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();
  });

  it("shows an empty state that leads to creating one", async () => {
    stubGet("/extractors", { items: [] });
    const { router, user } = renderRoute("/scoring?tab=extractors");
    expect(await screen.findByText("还没有答案抽取器")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /新建抽取器/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/scoring/extractors/new"));
  });

  it("lists built-in presets as read-only with save-as and no delete", async () => {
    renderRoute("/scoring?tab=extractors");
    const row = (await screen.findByText("选项字母")).closest("tr")!;
    expect(within(row).getByText("内置")).toBeInTheDocument();
    expect(within(row).getByText("只读")).toBeInTheDocument();
    expect(within(row).getByText("remove_until → regex")).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "另存为 选项字母" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "查看 选项字母" })).toBeInTheDocument();
    expect(within(row).queryByRole("button", { name: /^删除/ })).not.toBeInTheDocument();
  });

  it("opens the editor prefilled when saving a built-in preset as", async () => {
    const { router, user } = renderRoute("/scoring?tab=extractors");
    await user.click(await screen.findByRole("button", { name: "另存为 选项字母" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/scoring/extractors/new"));
    expect(router.state.location.search).toBe("?from=builtin%3Aanswer-letter");
    expect(await screen.findByLabelText("名称")).toHaveValue("选项字母（副本）");
    expect(screen.getByRole("combobox", { name: "步骤 2 类型" })).toBeInTheDocument();
  });
});

describe("judges tab", () => {
  it("shows loading", async () => {
    hangRoute("get", "/judges");
    renderRoute("/scoring?tab=judges");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows an error", async () => {
    failRoute("get", "/judges", 500, "studio.internal");
    renderRoute("/scoring?tab=judges");
    expect(await screen.findByRole("alert")).toHaveTextContent("服务端内部错误，请查看服务日志");
  });

  it("shows an empty state", async () => {
    stubGet("/judges", { items: [] });
    renderRoute("/scoring?tab=judges");
    expect(await screen.findByText("还没有裁判模板")).toBeInTheDocument();
  });

  it("lists type, scale size and the recommended model", async () => {
    renderRoute("/scoring?tab=judges");
    const mine = (await screen.findByText("0–10 分质量评分")).closest("tr")!;
    expect(within(mine).getByText("分档（pattern）")).toBeInTheDocument();
    expect(within(mine).getByText("3")).toBeInTheDocument();
    expect(within(mine).getByText("Qwen/Qwen3-0.6B-3a8f")).toBeInTheDocument();
    const builtin = screen.getByText("严格对错").closest("tr")!;
    expect(within(builtin).getByText("内置")).toBeInTheDocument();
    expect(within(builtin).getByText("未指定")).toBeInTheDocument();
    expect(within(builtin).queryByRole("button", { name: /^删除/ })).not.toBeInTheDocument();
  });

  it("deletes a user template after confirmation", async () => {
    const { user } = renderRoute("/scoring?tab=judges");
    await user.click(await screen.findByLabelText("删除 0–10 分质量评分"));
    await user.click(await confirmDelete());
    await waitFor(() => expect(screen.queryByText("0–10 分质量评分")).not.toBeInTheDocument());
    expect(screen.getByText("严格对错")).toBeInTheDocument();
  });
});

describe("scorers tab", () => {
  it("shows loading", async () => {
    hangRoute("get", "/scorers");
    renderRoute("/scoring?tab=scorers");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows an error", async () => {
    failRoute("get", "/scorers", 500, "studio.internal");
    renderRoute("/scoring?tab=scorers");
    expect(await screen.findByRole("alert")).toHaveTextContent("服务端内部错误，请查看服务日志");
  });

  it("shows an empty state that leads to creating one", async () => {
    stubGet("/scorers", { items: [] });
    const { router, user } = renderRoute("/scoring?tab=scorers");
    expect(await screen.findByText("还没有评分函数")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /新建评分函数/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/scoring/scorers/new"));
  });

  it("lists scorers with report metric and who uses them", async () => {
    renderRoute("/scoring?tab=scorers");
    const row = (await screen.findByRole("link", { name: "exact_or_contains" })).closest("tr")!;
    expect(within(row).getByText("accuracy")).toBeInTheDocument();
    expect(within(row).getByText("基准 faq")).toBeInTheDocument();
    expect(within(row).getByText(/抽取结果等于参考答案记 1/)).toBeInTheDocument();
  });

  it("shows the in-use error when deleting a referenced scorer", async () => {
    const { user } = renderRoute("/scoring?tab=scorers");
    await user.click(await screen.findByLabelText("删除 exact_or_contains"));
    await user.click(await confirmDelete());
    expect(await screen.findByText("仍被引用，不能删除：faq")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "exact_or_contains" })).toBeInTheDocument();
  });
});
