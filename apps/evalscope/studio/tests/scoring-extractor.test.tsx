import { screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { db } from "../src/mocks/db";
import { server } from "./server";
import { failRoute, findLoading, hangRoute, renderRoute, spyRequests, stubGet } from "./utils";

const COPY = "/scoring/extractors/new?from=builtin%3Aanswer-letter";

function seedMine() {
  db.extractors.push({
    id: "ex_mine00001",
    builtin: false,
    name: "我的抽取器",
    description: "取最后一个数",
    filters: [{ name: "regex", args: { regex_pattern: "(\\d+)", group_select: -1, fallback: "" } }],
    revision: 3,
  });
}

describe("ExtractorEditor loading and errors", () => {
  it("shows a skeleton while the extractor loads", async () => {
    hangRoute("get", "/extractors/*");
    renderRoute("/scoring/extractors/ex_mine00001");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the not-found error with a way back", async () => {
    failRoute("get", "/extractors/*", 404, "studio.not_found", { kind: "extractor", id: "ex_nope" });
    renderRoute("/scoring/extractors/ex_nope");
    expect(await screen.findByRole("alert")).toHaveTextContent("对象不存在或已被删除");
    expect(screen.getByRole("link", { name: "返回列表" })).toBeInTheDocument();
  });

  it("starts empty for a new extractor and asks for a name and a step on save", async () => {
    const { user } = renderRoute("/scoring/extractors/new");
    expect(await screen.findByText("还没有步骤，点击“添加步骤”开始。")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("请填写名称")).toBeInTheDocument();
    expect(screen.getByText(/还没有步骤/)).toHaveAttribute("role", "alert");
  });
});

describe("ExtractorEditor built-in preset", () => {
  it("is read-only and offers save as instead of save", async () => {
    const { router, user } = renderRoute("/scoring/extractors/builtin%3Aanswer-letter");
    expect(
      await screen.findByText("内置对象只读。点“另存为”会基于它创建一份自己的版本，之后可以随意修改。"),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("名称")).toBeDisabled();
    expect(screen.getByLabelText("名称")).toHaveValue("选项字母");
    expect(screen.getByRole("combobox", { name: "步骤 1 类型" })).toBeDisabled();
    expect(await screen.findByLabelText(/^delimiter/)).toBeDisabled();
    expect(screen.queryByRole("button", { name: "保存" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "添加步骤" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "上移步骤 2" })).not.toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "另存为" })[0]);
    await waitFor(() => expect(router.state.location.pathname).toBe("/scoring/extractors/new"));
    expect(router.state.location.search).toBe("?from=builtin%3Aanswer-letter");
    expect(await screen.findByLabelText("名称")).toHaveValue("选项字母（副本）");
    expect(screen.getByLabelText("名称")).toBeEnabled();
  });
});

describe("ExtractorEditor steps", () => {
  it("adds a step from the catalog and builds its argument form from the filter definition", async () => {
    const { user } = renderRoute("/scoring/extractors/new");
    await user.click(await screen.findByRole("button", { name: "添加步骤" }));
    await user.click(await screen.findByText("regex"));

    // string (required), int with default, string with default — as declared by /catalog/filters
    const pattern = await screen.findByLabelText(/^regex_pattern/);
    expect(pattern).toHaveValue("");
    expect(screen.getByLabelText("group_select")).toHaveAttribute("placeholder", "0");
    expect(screen.getByLabelText("fallback")).toHaveAttribute("placeholder", "[invalid]");
    expect(screen.getByText("默认 0")).toBeInTheDocument();
    expect(screen.getByText("正则表达式；用括号 ( ) 圈出要取的部分，没有括号时取整个匹配。")).toBeInTheDocument();
  });

  it("requires a name, a required argument and blocks the request until they are filled", async () => {
    const posts = spyRequests("post", "/extractors");
    const { user } = renderRoute("/scoring/extractors/new");
    await user.click(await screen.findByRole("button", { name: "添加步骤" }));
    await user.click(await screen.findByText("regex"));
    await user.type(screen.getByLabelText("名称"), "最后一个数字");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("“regex_pattern”为必填")).toBeInTheDocument();
    expect(posts).toHaveLength(0);
  });

  it("creates an extractor with the literal wire body and opens it afterwards", async () => {
    const posts = spyRequests("post", "/extractors");
    const { router, user } = renderRoute("/scoring/extractors/new");
    await user.click(await screen.findByRole("button", { name: "添加步骤" }));
    await user.click(await screen.findByText("remove_until"));
    await user.type(await screen.findByLabelText(/^delimiter/), "</think>");
    await user.type(screen.getByLabelText("名称"), "去思考过程");
    await user.type(screen.getByLabelText("说明"), "只留思考之后的内容");
    await user.click(screen.getByRole("button", { name: "保存" }));

    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toEqual({
      name: "去思考过程",
      description: "只留思考之后的内容",
      filters: [{ name: "remove_until", args: { delimiter: "</think>" } }],
    });
    expect(posts[0].headers.get("X-Studio-Client")).toBe("1");
    await waitFor(() => expect(router.state.location.pathname).toMatch(/^\/scoring\/extractors\/ex_/));
    expect(await screen.findByText("编辑答案抽取器")).toBeInTheDocument();
  });

  it("saves with Enter pressed in the name field", async () => {
    const posts = spyRequests("post", "/extractors");
    const { user } = renderRoute("/scoring/extractors/new");
    await user.click(await screen.findByRole("button", { name: "添加步骤" }));
    await user.click(await screen.findByText("remove_whitespace"));
    await user.type(screen.getByLabelText("名称"), "去空白{Enter}");
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toMatchObject({ name: "去空白", filters: [{ name: "remove_whitespace", args: {} }] });
  });

  it("reorders steps with the keyboard and sends them in the new order", async () => {
    const posts = spyRequests("post", "/extractors");
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    expect(screen.getByRole("button", { name: "上移步骤 1" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "下移步骤 2" })).toBeDisabled();

    screen.getByRole("button", { name: "下移步骤 1" }).focus();
    await user.keyboard("{Enter}");
    // the first card is now the regex step
    await waitFor(() =>
      expect(screen.getAllByLabelText(/^(delimiter|regex_pattern)/)[0]).toHaveValue(
        "(?:ANSWER|答案)\\s*[:：]\\s*([A-J])",
      ),
    );
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    const filters = (posts[0].body as { filters: { name: string }[] }).filters;
    expect(filters.map((f) => f.name)).toEqual(["regex", "remove_until"]);
    expect(filters[0]).toEqual({
      name: "regex",
      args: { regex_pattern: "(?:ANSWER|答案)\\s*[:：]\\s*([A-J])", group_select: -1, fallback: "" },
    });
  });

  it("builds integer and boolean argument controls from the catalog", async () => {
    stubGet("/catalog/filters", {
      items: [
        {
          name: "take_first_k",
          args: [{ name: "k", type: "int", required: true }],
          description: { zh: "多次采样时取前 k 个", en: "First k" },
        },
        {
          name: "demo_flag",
          args: [{ name: "strip", type: "bool", default: true }],
          description: { zh: "演示开关", en: "Demo" },
        },
      ],
    });
    const posts = spyRequests("post", "/extractors");
    const { user } = renderRoute("/scoring/extractors/new");
    await user.click(await screen.findByRole("button", { name: "添加步骤" }));
    await user.click(await screen.findByText("take_first_k"));
    await user.click(screen.getByRole("button", { name: "添加步骤" }));
    await user.click(await screen.findByText("demo_flag"));

    const k = await screen.findByLabelText(/^k/);
    expect(k).toHaveAttribute("role", "spinbutton");
    const strip = screen.getByRole("switch", { name: "strip" });
    expect(strip).toBeChecked(); // catalog default is true
    await user.click(strip);
    expect(strip).not.toBeChecked();

    await user.type(screen.getByLabelText("名称"), "取前三个");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("“k”为必填")).toBeInTheDocument();
    expect(posts).toHaveLength(0);

    await user.type(k, "3");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].body).toMatchObject({
      filters: [
        { name: "take_first_k", args: { k: 3 } },
        { name: "demo_flag", args: { strip: false } },
      ],
    });
  });

  it("deletes a step", async () => {
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    await user.click(screen.getByRole("button", { name: "删除步骤 1" }));
    await waitFor(() => expect(screen.queryByLabelText(/^delimiter/)).not.toBeInTheDocument());
    expect(screen.getByLabelText(/^regex_pattern/)).toBeInTheDocument();
  });

  it("warns about a repeated step type and shows the server's duplicate_filter error", async () => {
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    await user.click(screen.getByRole("combobox", { name: "步骤 2 类型" }));
    const options = await screen.findAllByTitle("remove_until");
    await user.click(options[options.length - 1]);
    expect((await screen.findAllByText(/重复了/)).length).toBe(2);
    // required argument of the second remove_until is empty after the type switch; fill it
    await user.type(screen.getAllByLabelText(/^delimiter/)[1], "x");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("同一种步骤（remove_until）只能出现一次")).toBeInTheDocument();
  });

  it("restores an argument to its catalog default", async () => {
    const { user } = renderRoute(COPY);
    const group = await screen.findByLabelText("group_select");
    expect(group).toHaveValue("-1");
    await user.click(screen.getByRole("button", { name: "恢复 group_select 的默认值" }));
    await waitFor(() => expect(screen.getByLabelText("group_select")).toHaveValue(""));
  });
});

describe("ExtractorEditor try-it", () => {
  it("runs the sample outputs and marks unmatched lines", async () => {
    const posts = spyRequests("post", "/extractors/test");
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    const box = screen.getByLabelText("模型输出（每行一条）");
    expect(box).toHaveValue("Let me think. ANSWER: B\nI think it's (C)");
    await user.click(screen.getByRole("button", { name: "运行" }));

    const table = await screen.findByRole("table");
    const rows = within(table).getAllByRole("row");
    expect(rows).toHaveLength(3);
    expect(within(rows[1]).getByText("Let me think. ANSWER: B")).toBeInTheDocument();
    expect(within(rows[1]).getByText("B")).toBeInTheDocument();
    expect(within(rows[2]).getByText("I think it's (C)")).toBeInTheDocument();
    expect(within(rows[2]).getByText("未匹配")).toBeInTheDocument();

    expect(posts[0].body).toEqual({
      filters: [
        { name: "remove_until", args: { delimiter: "</think>" } },
        {
          name: "regex",
          args: { regex_pattern: "(?:ANSWER|答案)\\s*[:：]\\s*([A-J])", group_select: -1, fallback: "" },
        },
      ],
      outputs: ["Let me think. ANSWER: B", "I think it's (C)"],
    });
  });

  it("turns a literal \\n into a line break inside one output and skips blank lines", async () => {
    const posts = spyRequests("post", "/extractors/test");
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    const box = screen.getByLabelText("模型输出（每行一条）");
    await user.clear(box);
    await user.paste("a\\nb\n\n   \nc");
    expect(screen.getByText("共 2 条")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "运行" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect((posts[0].body as { outputs: string[] }).outputs).toEqual(["a\nb", "c"]);
  });

  it("shows a per-row error in red", async () => {
    server.use(
      http.post("*/api/v1/studio/extractors/test", () =>
        HttpResponse.json({ results: [{ input: "boom", output: "", error: "bad escape \\q at position 0" }] }),
      ),
    );
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    await user.click(screen.getByRole("button", { name: "运行" }));
    expect(await screen.findByText("出错")).toBeInTheDocument();
    expect(screen.getByText("bad escape \\q at position 0")).toBeInTheDocument();
  });

  it("shows request errors with their localized text", async () => {
    failRoute("post", "/extractors/test", 400, "extractor.unknown_filter", { name: "zzz" });
    const { user } = renderRoute(COPY);
    await screen.findByLabelText(/^delimiter/);
    await user.click(screen.getByRole("button", { name: "运行" }));
    expect(await screen.findByText("未知的抽取步骤：zzz")).toBeInTheDocument();
  });

  it("needs a step before it can run", async () => {
    renderRoute("/scoring/extractors/new");
    expect(await screen.findByText("先在左侧添加至少一个步骤。")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "运行" })).toBeDisabled();
  });
});

describe("ExtractorEditor editing a saved extractor", () => {
  it("updates with the revision it loaded", async () => {
    seedMine();
    const puts = spyRequests("put", "/extractors/ex_mine00001");
    const { user } = renderRoute("/scoring/extractors/ex_mine00001");
    const name = await screen.findByLabelText("名称");
    expect(name).toHaveValue("我的抽取器");
    await user.clear(name);
    await user.type(name, "新名字");
    await user.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].body).toEqual({
      name: "新名字",
      description: "取最后一个数",
      filters: [{ name: "regex", args: { regex_pattern: "(\\d+)", group_select: -1, fallback: "" } }],
      revision: 3,
    });
    expect(await screen.findByText("已保存")).toBeInTheDocument();
  });

  it("offers to load the latest version on a revision conflict", async () => {
    seedMine();
    const current = { ...db.extractors[db.extractors.length - 1], name: "别人改过的名字", revision: 4 };
    failRoute("put", "/extractors/ex_mine00001", 409, "studio.revision_conflict", { current });
    const { user } = renderRoute("/scoring/extractors/ex_mine00001");
    await screen.findByLabelText("名称");
    await user.click(screen.getByRole("button", { name: "保存" }));
    expect(await screen.findByText("对象已被修改", { selector: ".ant-modal-confirm-title" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "载入最新" }));
    await waitFor(() => expect(screen.getByLabelText("名称")).toHaveValue("别人改过的名字"));
  });
});
