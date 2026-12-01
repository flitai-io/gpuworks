import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { http, HttpResponse, delay } from "msw";
import { describe, expect, it } from "vitest";
import type { CustomBenchmark } from "../src/api/types";
import { db, resetDb } from "../src/mocks/db";
import { customBenchmarks } from "../src/mocks/fixtures";
import { server } from "./server";
import { failRoute, findLoading, hangRoute, renderRoute, stubGet } from "./utils";
import { installXhrFormData } from "./xhr-formdata";

installXhrFormData();

const faq = customBenchmarks[0];

/** The Popconfirm's "删除" button is the last one in the DOM (rendered in a portal). */
async function confirmDelete(user: UserEvent) {
  const buttons = await screen.findAllByText("删除");
  await user.click(buttons[buttons.length - 1]);
}

describe("DatasetsPage: custom benchmarks tab", () => {
  it("shows a loading skeleton while the list is pending", async () => {
    hangRoute("get", "/benchmarks");
    renderRoute("/datasets");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the empty state with sample files and a create button", async () => {
    stubGet("/benchmarks", { items: [] });
    const { router, user } = renderRoute("/datasets");
    expect(await screen.findByText("还没有自定义基准")).toBeInTheDocument();
    const faqSample = screen.getByText("下载示例 faq.jsonl");
    expect(faqSample).toHaveAttribute("download", "faq.jsonl");
    expect(faqSample.getAttribute("href")).toMatch(/^data:application\/x-ndjson/);
    const lines = decodeURIComponent(faqSample.getAttribute("href") ?? "")
      .split("\n")
      .filter((l) => l.includes("{"));
    expect(lines).toHaveLength(3);
    expect(screen.getByText("下载示例 mcq.csv")).toHaveAttribute("download", "mcq.csv");
    const create = screen.getAllByText("新建自定义基准");
    await user.click(create[create.length - 1]);
    await waitFor(() => expect(router.state.location.pathname).toBe("/datasets/benchmarks/new"));
  });

  it("shows an error with retry", async () => {
    failRoute("get", "/benchmarks", 500, "studio.internal");
    const { user } = renderRoute("/datasets");
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
    server.resetHandlers();
    await user.click(screen.getByText("重试"));
    expect(await screen.findByText("客服 FAQ")).toBeInTheDocument();
  });

  it("renders a card per benchmark with type, subsets, scoring, status and references", async () => {
    renderRoute("/datasets");
    const card = await screen.findByTestId("benchmark-card-faq");
    expect(within(card).getByText("客服 FAQ")).toBeInTheDocument();
    expect(within(card).getByText("faq")).toBeInTheDocument();
    expect(within(card).getByText("问答")).toBeInTheDocument();
    expect(within(card).getByText("3 行")).toBeInTheDocument();
    expect(within(card).getByText("geo 2")).toBeInTheDocument();
    expect(within(card).getByText("math 1")).toBeInTheDocument();
    expect(within(card).getByText("抽取器：答案是…")).toBeInTheDocument();
    expect(within(card).getByText("评分函数：exact_or_contains")).toBeInTheDocument();
    expect(within(card).getByText("可用")).toBeInTheDocument();
    expect(within(card).getByText(/^被 \d+ 处引用$/)).toBeInTheDocument();
    expect(within(card).getByLabelText("编辑 faq")).toHaveAttribute("href", "/datasets/benchmarks/faq");
    expect(within(card).getByLabelText("用 faq 去评测")).toHaveAttribute("href", "/new?benchmark=custom:faq");
    const exp = within(card).getByLabelText("导出 faq");
    expect(exp).toHaveAttribute("href", "/api/v1/studio/benchmarks/faq/export?format=jsonl");
    expect(exp).toHaveAttribute("download");
    expect(screen.getByText("自定义基准 (1)")).toBeInTheDocument();
  });

  it("marks a benchmark whose data has row errors", async () => {
    const broken: CustomBenchmark = {
      ...faq,
      materialized: { ...faq.materialized, ok: false, error_count: 4, errors: [] },
    };
    stubGet("/benchmarks", { items: [broken] });
    renderRoute("/datasets");
    expect(await screen.findByText("4 行错误")).toBeInTheDocument();
  });

  it("explains why a referenced benchmark cannot be deleted (409)", async () => {
    const { user } = renderRoute("/datasets");
    await user.click(await screen.findByLabelText("删除 faq"));
    await confirmDelete(user);
    expect(await screen.findByText(/仍被引用，不能删除/)).toBeInTheDocument();
    expect(screen.getByTestId("benchmark-card-faq")).toBeInTheDocument();
  });

  it("deletes an unreferenced benchmark and falls back to the empty state", async () => {
    resetDb({ templates: [], tasks: [] });
    const { user } = renderRoute("/datasets");
    await user.click(await screen.findByLabelText("删除 faq"));
    await confirmDelete(user);
    expect(await screen.findByText("已删除基准 faq")).toBeInTheDocument();
    expect(await screen.findByText("还没有自定义基准")).toBeInTheDocument();
    expect(db.benchmarks).toHaveLength(0);
  });
});

describe("DatasetsPage: tabs and URL", () => {
  it("syncs the active tab with ?tab= and supports arrow keys", async () => {
    const { router, user } = renderRoute("/datasets?tab=builtin");
    const builtin = await screen.findByRole("tab", { name: "内置基准与缓存", selected: true });
    expect(builtin).toBeInTheDocument();
    const custom = screen.getByRole("tab", { name: /^自定义基准/ });
    await user.click(custom);
    expect(router.state.location.search).toBe("?tab=custom");
    custom.focus();
    await user.keyboard("{ArrowRight}{Enter}");
    await waitFor(() => expect(router.state.location.search).toBe("?tab=legacy"));
  });

  it("hides the classic-dataset tab and the cache card when the features are off", async () => {
    db.info.features.legacy_custom_datasets = false;
    db.info.features.dataset_cache = false;
    renderRoute("/datasets?tab=legacy");
    expect(await screen.findByRole("tab", { name: /^自定义基准/, selected: true })).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /上传的数据集/ })).not.toBeInTheDocument();
  });
});

describe("DatasetsPage: classic uploaded datasets tab", () => {
  it("lists datasets, previews rows, links to the converter and deletes", async () => {
    const { user } = renderRoute("/datasets?tab=legacy");
    expect(await screen.findByText("my_mcq")).toBeInTheDocument();
    expect(screen.getByText("选择题（general_mcq）")).toBeInTheDocument();
    expect(screen.getByText("12")).toBeInTheDocument();
    expect(screen.getByText("全部有效")).toBeInTheDocument();
    expect(screen.getByLabelText("把 my_mcq 转为自定义基准")).toHaveAttribute(
      "href",
      "/datasets/benchmarks/new?legacy=my_mcq",
    );

    await user.click(screen.getByLabelText("预览 my_mcq"));
    expect(await screen.findByText("1 + 1 = ?")).toBeInTheDocument();
    expect(screen.getByText("answer", { selector: "th" })).toBeInTheDocument();
    // The patch's preview names the subset and file it read and how many rows that file has.
    expect(screen.getByText("子集 default · 文件 default_val.jsonl · 共 1 行，显示前 1 行")).toBeInTheDocument();
    const drawer = screen.getByText("1 + 1 = ?").closest(".ant-drawer") as HTMLElement;
    fireEvent.keyDown(drawer.querySelector(".ant-drawer-content") as HTMLElement, { key: "Escape", keyCode: 27 });
    await waitFor(() => expect(screen.queryByText("1 + 1 = ?")).not.toBeInTheDocument());

    await user.click(screen.getByLabelText("删除 my_mcq"));
    await confirmDelete(user);
    expect(await screen.findByText("已删除数据集 my_mcq")).toBeInTheDocument();
    expect(await screen.findByText("还没有上传的数据集")).toBeInTheDocument();
  });

  it("shows a loading skeleton while the list is pending", async () => {
    server.use(
      http.get("*/api/v1/datasets/custom", async () => {
        await delay("infinite");
        return HttpResponse.json({});
      }),
    );
    renderRoute("/datasets?tab=legacy");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the server's error text (patch endpoints answer {error: text})", async () => {
    server.use(
      http.get("*/api/v1/datasets/custom", () => HttpResponse.json({ error: "disk is full" }, { status: 500 })),
    );
    renderRoute("/datasets?tab=legacy");
    expect(await screen.findByText("disk is full")).toBeInTheDocument();
    expect(screen.getByText("重试")).toBeInTheDocument();
  });

  it("shows the empty state", async () => {
    server.use(
      http.get("*/api/v1/datasets/custom", () => HttpResponse.json({ root: "/data/ds", types: [], datasets: [] })),
    );
    renderRoute("/datasets?tab=legacy");
    expect(await screen.findByText("还没有上传的数据集")).toBeInTheDocument();
  });

  it("uploads a dataset and refreshes the list", async () => {
    const { user } = renderRoute("/datasets?tab=legacy");
    await user.click(await screen.findByText("上传数据集", { selector: "button span" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("数据集名称"), "my_qa");
    const input = dialog.querySelector('input[type="file"]') as HTMLInputElement;
    await user.upload(
      input,
      new File(['{"query":"hi","response":"hello"}\n{"query":"yo"}\n'], "my_qa.jsonl", { type: "application/json" }),
    );
    expect(await within(dialog).findByText("my_qa.jsonl")).toBeInTheDocument();
    await user.click(within(dialog).getByText("上传", { selector: ".ant-modal-footer button span" }));
    expect(await screen.findByText("已上传数据集 my_qa")).toBeInTheDocument();
    expect(await screen.findByText("问答（general_qa）")).toBeInTheDocument();
    expect(db.legacy.datasets.map((d) => d.name)).toContain("my_qa");
  });

  it("shows per-row errors when the upload is rejected (400) and Esc closes the dialog", async () => {
    const { user } = renderRoute("/datasets?tab=legacy");
    await user.click(await screen.findByText("上传数据集", { selector: "button span" }));
    const dialog = await screen.findByRole("dialog");
    // Name validation is local.
    const name = within(dialog).getByLabelText("数据集名称");
    await user.type(name, "bad name");
    expect(await within(dialog).findByText(/名称只能包含字母/)).toBeInTheDocument();
    await user.clear(name);
    await user.type(name, "broken");
    const input = dialog.querySelector('input[type="file"]') as HTMLInputElement;
    await user.upload(
      input,
      new File(['{"query":"ok"}\n{"foo":"bar"}\n'], "broken.jsonl", { type: "application/json" }),
    );
    await user.click(within(dialog).getByText("上传", { selector: ".ant-modal-footer button span" }));
    expect(await within(dialog).findByText("validation failed")).toBeInTheDocument();
    expect(within(dialog).getByText(/第 2 行：missing query/)).toBeInTheDocument();
    expect(db.legacy.datasets.map((d) => d.name)).not.toContain("broken");
    fireEvent.keyDown(dialog, { key: "Escape", keyCode: 27 });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("requires a file; Enter in the name field submits the form", async () => {
    const { user } = renderRoute("/datasets?tab=legacy");
    await user.click(await screen.findByText("上传数据集", { selector: "button span" }));
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("数据集名称"), "nofile{Enter}");
    expect(await within(dialog).findByText("请选择要上传的文件")).toBeInTheDocument();
  });
});

describe("DatasetsPage: built-in benchmarks and cache tab", () => {
  it("lists built-in benchmarks only, with cache and requirement badges", async () => {
    renderRoute("/datasets?tab=builtin");
    expect(await screen.findByText("GSM8K")).toBeInTheDocument();
    expect(screen.getByText("ARC")).toBeInTheDocument();
    expect(screen.queryByText("客服 FAQ")).not.toBeInTheDocument();
    const arcRow = screen.getByText("ARC").closest("tr") as HTMLElement;
    expect(within(arcRow).getByText("需下载")).toBeInTheDocument();
    expect(within(arcRow).getByText("allenai/ai2_arc")).toBeInTheDocument();
    const gsmRow = screen.getByText("GSM8K").closest("tr") as HTMLElement;
    expect(within(gsmRow).getByText("已缓存")).toBeInTheDocument();
    expect(within(gsmRow).getByText("1,319")).toBeInTheDocument();
    const heRow = screen.getByText("HumanEval").closest("tr") as HTMLElement;
    expect(within(heRow).getByText("需沙箱")).toBeInTheDocument();
  });

  it("shows all built-in benchmarks on demand and searches by text", async () => {
    const { user } = renderRoute("/datasets?tab=builtin");
    await screen.findByText("GSM8K");
    expect(screen.queryByText("mmlu")).not.toBeInTheDocument();
    await user.click(screen.getByLabelText("显示全部内置基准"));
    expect(await screen.findByText("mmlu")).toBeInTheDocument();
    await user.type(screen.getByLabelText("搜索基准"), "gsm");
    await waitFor(() => expect(screen.queryByText("ARC")).not.toBeInTheDocument());
    expect(screen.getByText("GSM8K")).toBeInTheDocument();
  });

  it("shows the cache card: directory, offline mode, entries and the prepare command", async () => {
    const { user } = renderRoute("/datasets?tab=builtin");
    expect(await screen.findByText("/data/app/evalscope/modelscope")).toBeInTheDocument();
    expect(screen.getByText("自动")).toBeInTheDocument();
    expect(screen.getByText(/4 秒内连不上时/)).toBeInTheDocument();
    const entry = screen.getByText("AI-ModelScope/gsm8k", { selector: "td" });
    expect(entry.closest("tr")).toHaveTextContent("快照");
    expect(entry.closest("tr")).toHaveTextContent("4.0 MiB");
    // The offline preparation command runs this server's image; it is prefilled with the built-in
    // suites' benchmarks that are not cached (arc of the quick check-up, aime25 of math).
    const card = screen.getByText("数据集缓存").closest(".ant-card") as HTMLElement;
    const input = within(card).getByLabelText("要准备的基准（空格分隔）");
    await waitFor(() => expect(input).toHaveValue("arc aime25"));
    expect(within(card).getByText("已预填内置套餐里还没有缓存的基准，可以改。")).toBeInTheDocument();
    const prefix = 'docker run --rm -v "$PWD:/out" gpuworks/evalscope:1.14.0-r5 evalscope-studio prepare-offline';
    expect(within(card).getByTestId("offline-command")).toHaveTextContent(
      `${prefix} arc aime25 -o /out/evalscope-datasets.tar.gz`,
    );
    await user.clear(input);
    await user.type(input, "sciq gsm8k");
    // gsm8k ships in the image: left out of the command, and said so
    expect(within(card).getByTestId("offline-command")).toHaveTextContent(
      `${prefix} sciq -o /out/evalscope-datasets.tar.gz`,
    );
    expect(within(card).getByText(/gsm8k 的数据集已内置在镜像里/)).toBeInTheDocument();
    await user.click(within(card).getByRole("button", { name: "复制离线准备命令" }));
    expect(await navigator.clipboard.readText()).toBe(`${prefix} sciq -o /out/evalscope-datasets.tar.gz`);
    // Per-row copy button for datasets that still need a download; bundled ones are marked.
    await user.click(screen.getByLabelText("复制 arc 的离线准备命令"));
    expect(await navigator.clipboard.readText()).toBe(`${prefix} arc -o /out/evalscope-datasets.tar.gz`);
    const gsmRow = screen.getByText("GSM8K").closest("tr") as HTMLElement;
    expect(within(gsmRow).getByText("镜像内置")).toBeInTheDocument();
  });

  it("warns when the bundled datasets could not be seeded into the cache", async () => {
    db.info.offline.seed_failed = ["AI-ModelScope/gsm8k@master"];
    renderRoute("/datasets?tab=builtin");
    expect(
      await screen.findByText(/镜像内置的数据集没能放进缓存目录（AI-ModelScope\/gsm8k@master），该目录可能只读/),
    ).toBeInTheDocument();
  });

  it("imports an archive into the cache with a dataset id", async () => {
    const { user } = renderRoute("/datasets?tab=builtin");
    await screen.findByText("/data/app/evalscope/modelscope");
    const card = screen.getByText("数据集缓存").closest(".ant-card") as HTMLElement;
    const input = card.querySelector('input[type="file"]') as HTMLInputElement;
    const submit = within(card).getByText("导入", { selector: "button span" }).closest("button") as HTMLElement;
    expect(submit).toBeDisabled();
    await user.upload(input, new File(["tar"], "ifeval.tar.gz", { type: "application/gzip" }));
    expect(await within(card).findByText("ifeval.tar.gz")).toBeInTheDocument();
    await user.type(within(card).getByLabelText("数据集 ID（可选）"), "opencompass/ifeval");
    await user.click(submit);
    // The import answers {imported, files, cache}; the card shows the cache listing from it.
    expect(await screen.findByText("已导入 opencompass/ifeval（1 个文件）")).toBeInTheDocument();
    expect(await within(card).findByText("opencompass/ifeval", { selector: "td" })).toBeInTheDocument();
  });

  it("explains when cache import is disabled and hides the card without the feature", async () => {
    db.cache.import_enabled = false;
    const { unmount } = renderRoute("/datasets?tab=builtin");
    expect(await screen.findByText(/未开启缓存导入/)).toBeInTheDocument();
    unmount();
    db.info.features.dataset_cache = false;
    renderRoute("/datasets?tab=builtin");
    await screen.findByText("GSM8K");
    expect(screen.queryByText("数据集缓存")).not.toBeInTheDocument();
  });

  it("shows an error when the catalog cannot be loaded", async () => {
    failRoute("get", "/catalog/benchmarks", 500, "studio.internal");
    renderRoute("/datasets?tab=builtin");
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
  });
});
