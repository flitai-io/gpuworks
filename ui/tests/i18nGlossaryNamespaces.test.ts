// The glossary's forbidden terms, run through scripts/i18n-check.mjs on an
// extra locale root: a term may name the namespaces that are its own domain
// (glossary "namespaces"), and a forbidden phrase that is such a term is
// allowed there and nowhere else.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const scratch = fs.mkdtempSync(path.join(os.tmpdir(), "gpuworks-glossary-"));
after(() => fs.rmSync(scratch, { recursive: true, force: true }));

function locales(name: string, namespace: string, en: Record<string, string>, zh: Record<string, string>): string {
  const root = path.join(scratch, name);
  for (const [language, values] of [["en", en], ["zh", zh]] as const) {
    fs.mkdirSync(path.join(root, language), { recursive: true });
    fs.writeFileSync(path.join(root, language, `${namespace}.json`), JSON.stringify({ glossaryProbe: values }));
  }
  return root;
}

function check(root: string) {
  return spawnSync("node", [path.join(repo, "scripts/i18n-check.mjs")], {
    encoding: "utf8",
    env: { ...process.env, GPUWORKS_I18N_EXTRA_LOCALES: root },
  });
}

const glossary = JSON.parse(fs.readFileSync(path.join(repo, "ui/i18n/glossary.json"), "utf8")) as {
  terms: { term_en: string; namespaces?: string[]; forbidden?: Record<string, string[]> }[];
};

test("the glossary keeps Run forbidding Job, and Job owns the app namespaces and the pages that list job runs", () => {
  const run = glossary.terms.find((term) => term.term_en === "Run");
  const job = glossary.terms.find((term) => term.term_en === "Job");
  assert.deepEqual(run?.forbidden?.en, ["Job"]);
  assert.deepEqual(job?.namespaces, ["apps", "appJobs", "tasks", "nodes", "scheduling", "dashboard"]);
});

test("Job next to run is the app's own word in an app namespace", () => {
  const root = locales("app-namespace", "appJobs", { text: "Run the job; runs of this job are listed below" }, { text: "执行任务；任务执行列在下面" });
  const result = check(root);
  assert.equal(result.status, 0, result.stderr);
});

test("Job next to run is still a misuse of the benchmark term elsewhere", () => {
  const root = locales("benchmark-namespace", "evaluations", { text: "Run the job" }, { text: "开始运行" });
  const result = check(root);
  assert.equal(result.status, 1);
  assert.match(result.stderr, /en locale uses forbidden term "Job" for Run/);
});

test("other forbidden terms still apply inside the app namespaces", () => {
  const root = locales("app-namespace-zh", "apps", { text: "Each job run holds its cards" }, { text: "每个作业独占它的卡" });
  const result = check(root);
  assert.equal(result.status, 1);
  assert.match(result.stderr, /zh locale uses forbidden term "作业" for Job Run/);
});
