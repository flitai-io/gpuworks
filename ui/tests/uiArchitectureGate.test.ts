import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

// Keep intentionally forbidden imports outside the UI tree scanned by CI.
const forbidden = JSON.parse(readFileSync(new URL("../../scripts/ui_forbidden_fixtures.json", import.meta.url), "utf8"));
const inventory = "scripts/" + forbidden.script;

// The least the style checks need: one file Zeron installed, and one variable set and used.
function styleFixture(root: string) {
  const dir = join(root, "ui/src/components/ui");
  mkdirSync(dir, { recursive: true });
  mkdirSync(join(root, "ui/.zeron"), { recursive: true });
  writeFileSync(join(dir, "button.tsx"), "export {};\n");
  writeFileSync(join(root, "ui/src/app.css"), ":root { --fg: #123456; }\nbody { color: var(--fg); }\n");
  const installedHash = createHash("sha256").update("export {};\n").digest("hex");
  writeFileSync(join(root, "ui/.zeron/install-state.json"), JSON.stringify({ installations: [
    { fileHashes: { "src/components/ui/button.tsx": { installedHash: "older" } } }, { fileHashes: { "src/components/ui/button.tsx": { installedHash } } },
  ] }));
}

test("the style audit reports an edited Zeron file, an undefined variable and a written colour", (t) => {
  const root = mkdtempSync(join(tmpdir(), "gpuworks-style-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  mkdirSync(join(root, "scripts"));
  copyFileSync(new URL("../../scripts/ui_style_audit.mjs", import.meta.url), join(root, "scripts/ui_style_audit.mjs"));
  styleFixture(root);
  const page = join(root, "ui/src/Page.tsx");
  const run = (...args: string[]) => spawnSync("node", ["scripts/ui_style_audit.mjs", ...args], { cwd: root, encoding: "utf8" });
  // Set in code, given a fallback, or only mentioned in a comment: all fine.
  writeFileSync(page, '// was #ff0000 and var(--gone)\nconst s = { "--w": "1px", width: "var(--w)", color: "var(--other, red)", href: "#/nodes" };\n');
  for (const mode of ["managed", "vars"]) assert.equal(run(mode).status, 0, run(mode).stdout);
  assert.equal(run("colors").stdout.trim(), "0", "the palette's own file is not counted");

  writeFileSync(page, 'const s = { color: "#ff0000", background: "rgba(0, 0, 0, .5)", border: "var(--gone)", className: "bg-(--gone-too)" };\n');
  assert.equal(run("colors").stdout.trim(), "2");
  assert.match(run("colors", "--list").stdout, /^2\tui\/src\/Page\.tsx$/m);
  // Shapes (square, circle, pill, the end of a bar) and tokens are not counted; a comment is not either.
  writeFileSync(join(root, "ui/src/page.css"), "/* border-radius: 4px */ .a { border-radius: 4px; } .b { border-top-left-radius: 0.5rem; } .c { border-radius: 50%; } .d { border-radius: 0 var(--radius-md); } .e { border-radius: 999px; } .f { border-radius: 2px; }\n");
  assert.equal(run("radii").stdout.trim(), "2");
  writeFileSync(join(root, "ui/src/radius.tsx"), 'const s = { borderRadius: 6, width: 8 }; const c = "rounded-[7px] rounded-t-[5px] rounded-lg rounded-[var(--radius-md)]";\n');
  assert.match(run("radii", "--list").stdout, /^3\tui\/src\/radius\.tsx$/m);
  const vars = run("vars");
  assert.equal(vars.status, 1);
  assert.match(vars.stdout, /Page\.tsx:1 --gone is not defined/);
  assert.match(vars.stdout, /--gone-too is not defined/);

  writeFileSync(join(root, "ui/src/components/ui/button.tsx"), "export {}; // edited\n");
  const managed = run("managed");
  assert.equal(managed.status, 1);
  assert.match(managed.stdout, /modified src\/components\/ui\/button\.tsx/);
  rmSync(join(root, "ui/src/components/ui/button.tsx"));
  assert.match(run("managed").stdout, /missing  src\/components\/ui\/button\.tsx/);
});

test("the table audit reports a list without search or pager, a table drawn directly, and counts the old ones", (t) => {
  const root = mkdtempSync(join(tmpdir(), "gpuworks-tables-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  mkdirSync(join(root, "scripts"));
  copyFileSync(new URL("../../scripts/ui_style_audit.mjs", import.meta.url), join(root, "scripts/ui_style_audit.mjs"));
  styleFixture(root);
  const page = join(root, "ui/src/Page.tsx");
  const run = (source: string, ...mode: string[]) => {
    writeFileSync(page, source);
    return spawnSync("node", ["scripts/ui_style_audit.mjs", ...mode], { cwd: root, encoding: "utf8" });
  };
  const good = [
    '<ResourceTable<Row> tableId="a" columns={columns} search={{ label: "x", text: (row) => [row.name] }} />',
    '<ResourceTable embedded pagination={false} data={rows} />',
    "// No table search: the page's own box covers it\n<ResourceTable data={rows} />",
    'import { TableCell, TableRow } from "./components/ui/table";',
  ];
  for (const source of good) assert.equal(run(source, "tables").status, 0, source);
  const bad: [string, RegExp][] = [
    ["<ResourceTable<Row> data={rows} />", /ui\/src\/Page\.tsx:1 a list without a search box/],
    // A search on something inside the table is not the table's own.
    ["<ResourceTable data={rows} toolbar={<Picker search={find} embedded />} />", /without a search box/],
    ["// No table search:\n<ResourceTable data={rows} />", /without a search box/],
    ["<ResourceTable search={search} pagination={false} />", /without a pager/],
    ['import { Table, TableBody } from "./components/ui/table";', /draws Zeron's Table itself/],
  ];
  for (const [source, message] of bad) {
    const result = run(source, "tables");
    assert.equal(result.status, 1, source);
    assert.match(result.stdout, message);
  }
  assert.equal(run(forbidden.tables, "oldtables").stdout.trim(), "2");
  assert.equal(run(forbidden.withoutTable, "oldtables").stdout.trim(), "0");
});

test("the UI and architecture gates enforce copy budgets", (t) => {
  const root = mkdtempSync(join(tmpdir(), "gpuworks-copy-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const dir = join(root, "ui/src/i18n/locales/zh");
  mkdirSync(dir, { recursive: true });
  const enDir = join(root, "ui/src/i18n/locales/en");
  mkdirSync(enDir, { recursive: true });
  writeFileSync(join(enDir, "common.json"), "{}");
  const page = join(root, "ui/src/Page.tsx");
  writeFileSync(page, "");
  mkdirSync(join(root, "scripts"));
  for (const file of ["check_architecture.sh", "check_ui_architecture.sh", "ui_copy_audit.mjs", "ui_overlay_imports.mjs", forbidden.script, "ui_locale_changes.mjs", "ui_style_audit.mjs"]) {
    copyFileSync(new URL("../../scripts/" + file, import.meta.url), join(root, "scripts", file));
  }
  styleFixture(root);
  copyFileSync(new URL("../" + forbidden.snapshot, import.meta.url), join(root, "ui/" + forbidden.snapshot));
  const setLongLimit = (limit: number) => writeFileSync(join(root, "scripts/arch-constraints.txt"),
    `ui_copy_long_strings\t${limit}\tmax\nui_copy_caveat_strings\t0\tmax\nui_copy_helper_strings\t0\tmax\nui_copy_message_strings\t0\tmax\nui_copy_sentences_strings\t0\tmax\nui_copy_clauses_strings\t0\tmax\nui_copy_command_strings\t0\tmax\nui_copy_en_strings\t0\tmax\nui_copy_inline_help_refs\t0\tmax\nui_common_locale_keys\t0\tmax\nee_ui_internal_imports\t0\tmax\nui_raw_color\t0\tmax\nui_raw_radius\t0\tmax\nui_old_tables\t0\tmax\n${forbidden.siteBudget}\t0\tmax\n${forbidden.styleBudget}\t0\tmax\n`);
  const run = (json: string, script = "check_ui_architecture.sh") => {
    writeFileSync(join(dir, "common.json"), json);
    return spawnSync("sh", [join("scripts", script)], { cwd: root, encoding: "utf8" });
  };
  setLongLimit(0);
  const ok = run(JSON.stringify({ title: "字".repeat(40), apiError: { X: "字".repeat(80) }, infoHelp: "字".repeat(200) }));
  assert.equal(ok.status, 0, ok.stderr);
  for (const [value, kind] of [["字".repeat(121), "long"], ["仅供参考", "caveat"], ["字".repeat(41), "helper"], ["一。二。三。", "sentences"]]) {
    const failure = run(JSON.stringify({ title: value }));
    assert.equal(failure.status, 1);
    assert.match(failure.stderr, new RegExp(kind + "\\tcommon:title"));
  }
  // Clauses chained with ； are sentences written to pass the sentence count;
  // one "problem；fix" pair and a colon that opens no chain are left alone.
  assert.equal(run(JSON.stringify({ title: "版本过旧；请先升级", label: "目标版本：{{version}}" })).status, 0);
  for (const value of ["色块按记账绘制：切片按上限计；黑线是实际占用。", "甲；乙；丙"]) {
    const failure = run(JSON.stringify({ title: value }));
    assert.equal(failure.status, 1);
    assert.match(failure.stderr, /clauses\tcommon:title/);
  }
  // A command the user types is a block's text (a *Command key), never part
  // of a sentence, not even inside a HelpTip.
  assert.equal(run(JSON.stringify({ uninstallCommand: "gpuworks-agent uninstall --state <目录>", note: "由 gpuworks agent 上报，经 sudo 写入" })).status, 0);
  for (const [key, value] of [["title", "请执行 gpuworks-agent uninstall"], ["infoHelp", "在主机上执行 sudo systemctl restart docker"], ["hint", "重新执行 kubectl apply"]]) {
    const failure = run(JSON.stringify({ [key]: value }));
    assert.equal(failure.status, 1);
    assert.match(failure.stderr, new RegExp("command\\tcommon:" + key));
  }
  const message = run(JSON.stringify({ apiError: { X: "字".repeat(81) } }));
  assert.equal(message.status, 1);
  assert.match(message.stderr, /message\tcommon:apiError\.X/);
  assert.doesNotMatch(message.stderr, /helper\t/);
  // A Help key keeps its 200 characters only inside a HelpTip.
  writeFileSync(page, '<HelpTip content={t("infoHelp")} />\n<Form.Item extra={t("infoHelp")} />\n<p className="muted">{t("infoHelp")}</p>\n<DetailSection title={t("title")} extra={<HelpTip content={t("infoHelp")} />}>\n');
  const inline = run(JSON.stringify({ infoHelp: "说明" }));
  assert.equal(inline.status, 1);
  assert.match(inline.stderr, /inlinehelp\tPage\.tsx:2/);
  assert.match(inline.stderr, /inlinehelp\tPage\.tsx:3/);
  assert.doesNotMatch(inline.stderr, /Page\.tsx:1/);
  assert.doesNotMatch(inline.stderr, /Page\.tsx:4/, "a HelpTip in a section title's extra is the HelpTip the rule asks for");
  writeFileSync(page, "");
  // Console overlays copied into ui/src/extensions/<id>/ are not this repository's code,
  // while files directly under ui/src/extensions/ belong to this repository and are still audited.
  mkdirSync(join(root, "ui/src/extensions/auditext/parts"), { recursive: true });
  writeFileSync(join(root, "ui/src/extensions/auditext/parts/EventDrawer.tsx"), '<p className="muted">{t("objectRequestedHelp")}</p>\n');
  const withOverlay = run(JSON.stringify({ infoHelp: "说明" }));
  assert.equal(withOverlay.status, 0, withOverlay.stderr);
  assert.match(withOverlay.stdout, /ui_copy_inline_help_refs 0\/0 \(max\)/);
  const extSdkFile = join(root, "ui/src/extensions/Shell.tsx");
  writeFileSync(extSdkFile, '<p className="muted">{t("infoHelp")}</p>\n');
  const extDirect = run(JSON.stringify({ infoHelp: "说明" }));
  assert.equal(extDirect.status, 1);
  assert.match(extDirect.stderr, /inlinehelp\textensions\/Shell\.tsx:1/);
  unlinkSync(extSdkFile);
  rmSync(join(root, "ui/src/extensions/auditext"), { recursive: true, force: true });
  writeFileSync(join(enDir, "common.json"), JSON.stringify({ title: "x".repeat(241) }));
  const english = run(JSON.stringify({ title: "短标题" }));
  assert.equal(english.status, 1);
  assert.match(english.stderr, /en\tcommon:title/);
  // common only shrinks: a new shared key is over the budget, a product error
  // code's text (one per code, kept in step by i18n-check) is not counted.
  writeFileSync(join(enDir, "common.json"), JSON.stringify({ apiError: { X: "Failed" } }));
  assert.equal(run(JSON.stringify({ apiError: { X: "失败" } })).status, 0);
  writeFileSync(join(enDir, "common.json"), JSON.stringify({ nodeDrawerTitle: "Node" }));
  const grown = run(JSON.stringify({ nodeDrawerTitle: "节点" }));
  assert.equal(grown.status, 1);
  assert.match(grown.stdout, /ui_common_locale_keys 1\/0 \(max\)/);
  assert.match(grown.stderr, /common\.json grew: put a feature's copy in its own namespace file/);
  writeFileSync(join(enDir, "common.json"), "{}");
  assert.notEqual(run("{").status, 0);
  const legacy = run(JSON.stringify({ title: "字".repeat(121) }), "check_architecture.sh");
  assert.equal(legacy.status, 1);
  assert.match(legacy.stderr, /long\tcommon:title/);

  // Refreshing the snapshot cannot authorize forbidden imports or styles.
  // A component with a type argument is a use like any other.
  writeFileSync(page, forbidden.threeSites);
  const refreshed = () => {
    assert.equal(spawnSync("node", [inventory, "--write"], { cwd: root }).status, 0);
    assert.equal(spawnSync("node", [inventory, "--check"], { cwd: root }).status, 1);
    const result = run(JSON.stringify({ title: "短标题" }));
    assert.equal(result.status, 1);
    return result.stdout;
  };
  assert.ok(refreshed().includes(forbidden.siteBudget + " 3/0 (max)"));
  writeFileSync(page, "");
  writeFileSync(join(root, "ui/src/page.css"), forbidden.style);
  assert.ok(refreshed().includes(forbidden.styleBudget + " 1/0 (max)"));
  unlinkSync(join(root, "ui/src/page.css"));

  assert.equal(spawnSync("node", [inventory, "--write"], { cwd: root }).status, 0);
  mkdirSync(join(root, "ui/tests"));
  for (const source of forbidden.imports) {
    writeFileSync(join(root, "ui/tests/host.tsx"), source);
    assert.equal(spawnSync("node", [inventory, "--check"], { cwd: root }).status, 1, source);
  }
  unlinkSync(join(root, "ui/tests/host.tsx"));
  writeFileSync(join(root, "ui/package.json"), forbidden.manifest);
  assert.equal(spawnSync("node", [inventory, "--check"], { cwd: root }).status, 1);
  unlinkSync(join(root, "ui/package.json"));

  setLongLimit(1);
  const slack = run(JSON.stringify({ title: "短标题" }));
  assert.equal(slack.status, 0, slack.stderr);
  assert.match(slack.stderr, /WARNING: ui_copy_long_strings is below its budget \(0 < 1\)/);

  // Settings pages own /settings#<tab> in location.hash, so useSearchParams is
  // forbidden in both SettingsPage.tsx and ui/src/pages/settings/, while a
  // comment mentioning it is allowed.
  mkdirSync(join(root, "ui/src/pages/settings"), { recursive: true });
  const settingsHost = join(root, "ui/src/pages/SettingsPage.tsx");
  const settingsTab = join(root, "ui/src/pages/settings/Tab.tsx");
  writeFileSync(settingsHost, "// Do not call useSearchParams here: it clears location.hash.\nexport const SettingsPage = () => null;\n");
  writeFileSync(settingsTab, "export const Tab = () => null;\n");
  const settingsCommentOk = run(JSON.stringify({ title: "短标题" }));
  assert.equal(settingsCommentOk.status, 0, settingsCommentOk.stderr);
  assert.match(settingsCommentOk.stdout, /settings pages preserve \/settings#<tab> hash/);

  writeFileSync(settingsHost, 'import { useSearchParams } from "react-router-dom";\nexport const SettingsPage = () => { const [p] = useSearchParams(); return p; };\n');
  const settingsHostBad = run(JSON.stringify({ title: "短标题" }));
  assert.equal(settingsHostBad.status, 1);
  assert.match(settingsHostBad.stderr, /SettingsPage\.tsx/);

  writeFileSync(settingsHost, "export const SettingsPage = () => null;\n");
  writeFileSync(settingsTab, 'import { useSearchParams } from "react-router-dom";\nexport const Tab = () => { const [p] = useSearchParams(); return p; };\n');
  const settingsTabBad = run(JSON.stringify({ title: "短标题" }));
  assert.equal(settingsTabBad.status, 1);
  assert.match(settingsTabBad.stderr, /pages\/settings\/Tab\.tsx/);
  rmSync(join(root, "ui/src/pages"), { recursive: true, force: true });
});

// The --base glue reads each changed locale file at the base with git show,
// lists the languages from the locale directories and keeps the source files
// the change does not touch: drive it through a real repository.
test("ui-check --base skips the walk only for locale changes that add product error texts", (t) => {
  const root = mkdtempSync(join(tmpdir(), "gpuworks-locale-base-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const git = (...args: string[]) => {
    const r = spawnSync("git", ["-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", ...args], { cwd: root, encoding: "utf8" });
    assert.equal(r.status, 0, r.stderr);
    return r.stdout;
  };
  mkdirSync(join(root, "scripts"));
  for (const file of [forbidden.script, "ui_locale_changes.mjs"]) {
    copyFileSync(new URL("../../scripts/" + file, import.meta.url), join(root, "scripts", file));
  }
  const locales = join(root, "ui/src/i18n/locales");
  const write = (language: string, value: object) => {
    mkdirSync(join(locales, language), { recursive: true });
    writeFileSync(join(locales, language, "common.json"), JSON.stringify(value));
  };
  const base = { title: "T", apiError: { OLD: "old" } };
  write("en", base);
  write("zh", base);
  writeFileSync(join(root, "ui/src/main.tsx"), "");
  writeFileSync(join(root, "ui/src/App.tsx"), "");
  writeFileSync(join(root, "ui/src/navigation.tsx"), "");
  writeFileSync(join(root, "ui/src/Page.tsx"), 'export const x = t("apiError.OLD");\n');
  git("init", "-q");
  git("add", "-A");
  git("commit", "-q", "-m", "base");
  const affected = () => {
    const r = spawnSync("node", [inventory, "--base", "HEAD"], { cwd: root, encoding: "utf8" });
    assert.equal(r.status, 0, r.stderr);
    return { pages: JSON.parse(r.stdout), log: r.stderr };
  };
  const reset = () => { write("en", base); write("zh", base); };

  // A new apiError text in every language: nothing to walk, and the log names it.
  write("en", { ...base, apiError: { OLD: "old", NEW: "new" } });
  write("zh", { ...base, apiError: { OLD: "old", NEW: "新" } });
  let got = affected();
  assert.deepEqual(got.pages, []);
  assert.match(got.log, /only adds error texts, not walked \(ADR 0086\): common:apiError\.NEW/);

  // Every other change walks every page, with the reason in the log.
  for (const [en, zh, reason] of [
    [{ ...base, title: "changed" }, base, /common:title changes/],
    [{ ...base, hint: "h" }, { ...base, hint: "h" }, /common:hint is not under a prefix/],
    [{ ...base, apiError: { OLD: "old", NEW: "new" } }, base, /common:apiError\.NEW is not added in zh/],
  ] as const) {
    write("en", en);
    write("zh", zh);
    got = affected();
    assert.deepEqual(got.pages, ["*"]);
    assert.match(got.log, reason);
    reset();
  }

  // A removed locale file reads as absent after the change.
  unlinkSync(join(locales, "zh", "common.json"));
  got = affected();
  assert.deepEqual(got.pages, ["*"]);
  assert.match(got.log, /zh\/common\.json is removed/);
  reset();

  // A source file the change does not touch that names the new key literally
  // would render it.
  writeFileSync(join(root, "ui/src/Page.tsx"), 'export const x = t("apiError.NEW");\n');
  git("commit", "-q", "-am", "page names NEW");
  write("en", { ...base, apiError: { OLD: "old", NEW: "new" } });
  write("zh", { ...base, apiError: { OLD: "old", NEW: "新" } });
  got = affected();
  assert.deepEqual(got.pages, ["*"]);
  assert.match(got.log, /ui\/src\/Page\.tsx already names common:apiError\.NEW/);
});
