import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobGroup, jobOptions, jobResult, jobRun, list } from "./helpers/appFixtures.ts";

// The job run screens in Chinese: the terms of the glossary (任务执行, 执行分组,
// 结论, 检查) and the texts built from codes and parameters.

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount, message } = await appsHarness("zh");
const { cleanup, screen, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); });
after(() => closeChannels());

function serve() {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
}

test("a run's page in Chinese: the verdict, the note on a disagreeing exit code, the files not taken, the check's code and who created it", async () => {
  serve();
  appJobsApi.run = async () => jobRun({
    created_via: "app", created_by: null, group: "nightly",
    result: jobResult({ verdict: "fail", consistent: false, headline: { label: { en: "Mean throughput", zh: "平均吞吐" }, value: 12.5, unit: "Gflop/s" },
      checks: [{ id: "burn", status: "fail", entity: { kind: "gpu", gpu_index: 2 }, code: "APP_JOB_EXITED", params: { exit_code: "9" }, title: { en: "Burn-in", zh: "烤机" }, metrics: [] }] }),
    result_warnings: [{ code: "APP_JOB_RESULT_INVALID", params: { rank: "1", reason: "json", path: "" }, message: "bad json" }],
  });
  mount("/tasks/job-runs/jobrun-000000000001");
  const section = await screen.findByRole("region", { name: "结果" });
  assert.equal(j.result.verdict, "结论");
  assert.ok(within(section).getByText("结论"));
  assert.ok(within(section).getByText("平均吞吐 12.5 Gflop/s"));
  assert.ok(within(section).getByText(j.result.inconsistent));
  assert.ok(within(section).getByText(fill(j.resultWarning.APP_JOB_RESULT_INVALID, { rank: 1, detail: j.result.reason.json })));
  const row = within(within(section).getByRole("table", { name: j.result.checks })).getAllByRole("row")[1];
  assert.deepEqual(within(row).getAllByRole("cell").map((cell) => cell.textContent), [fill(j.result.gpu, { index: 2 }), "烤机", c.checkStatus.fail, fill(c.apiError.APP_JOB_EXITED, { exit_code: 9 }), "—"]);
  const facts = screen.getAllByRole("listitem").map((item) => item.textContent).join("|");
  assert.ok(facts.includes("创建方式应用"));
  assert.ok(facts.includes("创建者应用（未转交用户）"));
});

test("the form and the runs in Chinese: the card rule's default, a card held back and its refusal by code, a group's row", async () => {
  serve();
  const options = jobOptions();
  options.nodes[0].cards[1] = { ...options.nodes[0].cards[1], eligible: false, reason: "memory" };
  appJobsApi.options = async () => options;
  appJobsApi.list = async () => ({ items: [jobRun({ group: "nightly" })], next: "" });
  appJobsApi.group = async () => jobGroup();
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_CARD_INELIGIBLE", { node: "gpu-a", gpu_index: 1, reason: "memory" }, "no", 409); };
  const user = mount("/apps/instances/inst-1?tab=jobs");
  const jobs = await screen.findByRole("list", { name: j.jobs.title });
  await user.click(await within(jobs).findByRole("button", { name: fill(j.jobs.runAria, { job: "GPU 压力测试" }) }));
  const dialog = await screen.findByRole("dialog");
  assert.equal((await within(dialog).findByRole("radio", { name: "所有空闲卡" }) as HTMLInputElement).checked, true);
  assert.ok(within(dialog).getByText("显存不足"));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  assert.ok(await within(dialog).findByText(fill(c.apiError.APP_JOB_CARD_INELIGIBLE, { node: "gpu-a", gpu_index: 1, reason: j.cardReason.memory })));
  cleanup();
  mount("/apps/instances/inst-1?tab=runs");
  const row = (await screen.findByRole("table", { name: j.runs.title })).querySelector("[data-group=nightly]") as HTMLElement;
  assert.ok(row);
  assert.ok(await within(row).findByRole("button", { name: "停止整组 nightly" }));
  assert.ok(within(row).getByText("执行分组"));
});
