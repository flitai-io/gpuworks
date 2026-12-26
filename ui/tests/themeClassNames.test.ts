// A class name Tailwind does not know draws nothing and reports nothing:
// text-heading-md looks right in the code, leaves the text at its old size, and
// makes tailwind-merge drop the colour beside it. Tailwind itself is asked about
// every colour, size, radius and shadow class in the source, with the theme the
// console is built with.
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import ts from "typescript";
import { __unstable__loadDesignSystem } from "tailwindcss";

const src = fileURLToPath(new URL("../src/", import.meta.url));
const themed = /^(text|bg|border|ring|outline|fill|stroke|shadow|rounded|divide|from|via|to|accent|caret|decoration|placeholder)-/;

function files(dir: string, out: string[] = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    // extensions/<id>/ is another repository's code, copied in to build its console.
    if (entry.isDirectory()) { if (dir !== join(src, "extensions")) files(path, out); }
    else if (/\.(tsx?|css)$/.test(entry.name)) out.push(path);
  }
  return out;
}

// The words of every place that holds class names: a class attribute, a cn() call and its relatives, a *Class constant, and any
// string of several words.
export function classNames(text: string, file = "x.tsx") {
  const found: { name: string; line: number }[] = [];
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, file.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
  const collect = (node: ts.Node) => {
    if (ts.isStringLiteralLike(node) || ts.isTemplateHead(node) || ts.isTemplateMiddle(node) || ts.isTemplateTail(node)) {
      // `text-${size}`: the word that touches the inserted value is only part of a name.
      let words = node.text;
      if (ts.isTemplateHead(node) || ts.isTemplateMiddle(node)) words = words.replace(/\S+$/, "");
      if (ts.isTemplateMiddle(node) || ts.isTemplateTail(node)) words = words.replace(/^\S+/, "");
      const line = source.getLineAndCharacterOfPosition(node.getStart()).line + 1;
      for (const name of words.split(/\s+/).filter(Boolean)) found.push({ name, line });
      return;
    }
    // In a condition the strings are values, not classes: size === "text-only" ? "p-1" : "p-2".
    if (ts.isConditionalExpression(node)) { collect(node.whenTrue); collect(node.whenFalse); return; }
    if (ts.isBinaryExpression(node) && /^[=!]==?$/.test(node.operatorToken.getText())) return;
    ts.forEachChild(node, collect);
  };
  const visit = (node: ts.Node) => {
    if (ts.isJsxAttribute(node) && /class(name)?$/i.test(node.name.getText()) && node.initializer) return collect(node.initializer);
    if (ts.isCallExpression(node) && /^(cn|clsx|cx|cva|twMerge)$/.test(node.expression.getText())) return node.arguments.forEach(collect);
    if ((ts.isVariableDeclaration(node) || ts.isPropertyAssignment(node)) && /class(es|names?)?$/i.test(node.name.getText()) && node.initializer) return collect(node.initializer);
    // A list of classes kept anywhere else, such as a table of sizes.
    if (ts.isStringLiteralLike(node) && /\S\s+\S/.test(node.text)) return collect(node);
    ts.forEachChild(node, visit);
  };
  visit(source);
  return found;
}

async function theme() {
  const root = fileURLToPath(new URL("../", import.meta.url));
  return __unstable__loadDesignSystem(readFileSync(join(src, "app.css"), "utf8"), {
    base: src,
    loadStylesheet: async (id: string, base: string) => {
      const packages: Record<string, string> = { tailwindcss: "tailwindcss/index.css", "tw-animate-css": "tw-animate-css/dist/tw-animate.css" };
      const path = id.startsWith(".") ? join(base, id) : join(root, "node_modules", packages[id] ?? id);
      return { path, base: dirname(path), content: readFileSync(path, "utf8") };
    },
  });
}

test("every colour, size, radius and shadow class exists in the theme", async () => {
  const design = await theme(), own = new Set<string>(), used: { name: string; at: string }[] = [];
  for (const path of files(src)) {
    const text = readFileSync(path, "utf8");
    if (path.endsWith(".css")) { for (const m of text.matchAll(/\.((?:\\.|[\w-])+)/g)) own.add(m[1].replace(/\\/g, "")); continue; }
    // Its class groups are named after properties (border-w), not classes.
    if (relative(src, path) === "lib/utils.ts") continue;
    for (const { name, line } of classNames(text, path)) used.push({ name, at: `${relative(src, path)}:${line}` });
  }
  const plain = (name: string) => name.replace(/^(?:[^:[\]()]|\[[^\]]*\]|\([^)]*\))*:/, "");
  const last = (name: string): string => { const next = plain(name); return next === name ? name : last(next); };
  const checked = used.filter(({ name }) => themed.test(last(name).replace(/^!/, "")));
  assert.ok(checked.length > 500, `only ${checked.length} class names were read from the source`);
  const known = new Map<string, boolean>();
  const names = [...new Set(checked.map(({ name }) => name))];
  design.candidatesToCss(names).forEach((css, i) => known.set(names[i], css !== null));
  const unknown = checked.filter(({ name }) => !known.get(name) && !own.has(name));
  assert.deepEqual(unknown.map(({ name, at }) => `${at} ${name}`), [], "Tailwind makes no style for these; use a name from @theme in src/app.css");

  // The check itself: a wrong name is told from a right one.
  assert.deepEqual(design.candidatesToCss(["text-heading-md", "bg-surface-lifted", "text-heading", "bg-surface-raised"]).map((css) => css !== null), [false, false, true, true]);
});

test("class names are read from attributes, cn() and class constants, not from other strings", () => {
  const read = (text: string) => classNames(text).map(({ name }) => name);
  assert.deepEqual(read('<p id="text-other" className="text-a hover:bg-b" />'), ["text-a", "hover:bg-b"]);
  assert.deepEqual(read('cn("text-a", tone === "text-only" ? "bg-b" : "bg-c", { "bg-d": on })'), ["text-a", "bg-b", "bg-c", "bg-d"]);
  assert.deepEqual(read('const rowClass = `text-a bg-${tone} p-1`; const id = "text-b";'), ["text-a", "p-1"]);
  assert.deepEqual(read('const sizes = { sm: "text-a p-1", md: "text-b" };'), ["text-a", "p-1"]);
});
