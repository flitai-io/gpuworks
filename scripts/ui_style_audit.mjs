#!/usr/bin/env node
// ui_style_audit: faults in the console's styles that neither the type checker
// nor the build reports. Node built-ins only, no network.
//
//   node scripts/ui_style_audit.mjs managed   Zeron files whose content is not what the CLI installed
//   node scripts/ui_style_audit.mjs vars      var(--name) without a fallback where nothing defines --name
//   node scripts/ui_style_audit.mjs colors    number of colours written as a value instead of a token
//   node scripts/ui_style_audit.mjs colors --list   the same per file
//   node scripts/ui_style_audit.mjs radii     number of corner radii written as a value (--list per file)
//   node scripts/ui_style_audit.mjs tables    tables that miss the shared look, search or pager
//   node scripts/ui_style_audit.mjs oldtables number of tables drawn by hand (--list per file)
//
// managed, vars and tables exit 1 on a finding. colors and radii print a count for
// the budgets ui_raw_color and ui_raw_radius (scripts/arch-constraints.md). Class names that no
// stylesheet has are checked by ui/tests/themeClassNames.test.ts, which asks
// Tailwind itself.
import { createHash } from "node:crypto";
import { existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ui = join(resolve(dirname(fileURLToPath(import.meta.url)), ".."), "ui");
const src = join(ui, "src");
const [mode, option] = process.argv.slice(2);

function walk(dir, out = []) {
  for (const name of readdirSync(dir).sort()) {
    const path = join(dir, name);
    // A separately built console copies its pages to extensions/<id>/; they are not this repository's code.
    if (statSync(path).isDirectory()) { if (dirname(path) !== join(src, "extensions")) walk(path, out); }
    else if (/\.(tsx?|css)$/.test(name) && !/\.test\./.test(name)) out.push(path);
  }
  return out;
}
const blank = (text) => text.replace(/[^\n]/g, " ");
// Comments that start a line, and every CSS comment; "//" elsewhere may be a URL.
const read = (file) => {
  const text = readFileSync(file, "utf8").replace(/^[ \t]*\{?\/\*[\s\S]*?\*\/\}?/gm, blank);
  return file.endsWith(".css") ? text.replace(/\/\*[\s\S]*?\*\//g, blank) : text.replace(/^[ \t]*\/\/.*$/gm, "");
};
const sources = () => walk(src).map((file) => ({ file: relative(ui, file), text: read(file) }));

function managed() {
  const stateFile = join(ui, ".zeron/install-state.json");
  const installed = new Map();
  // A later record of the same file wins.
  for (const entry of JSON.parse(readFileSync(stateFile, "utf8")).installations ?? [])
    for (const [file, hashes] of Object.entries(entry.fileHashes ?? {})) installed.set(file, hashes.installedHash);
  if (!installed.size) throw new Error(`${stateFile} records no files`);
  const bad = [];
  for (const [file, hash] of installed) {
    const path = join(ui, file);
    if (!existsSync(path)) bad.push(`missing  ${file}`);
    else if (createHash("sha256").update(readFileSync(path)).digest("hex") !== hash) bad.push(`modified ${file}`);
  }
  for (const line of bad) console.log(`✗ ${line}`);
  console.log(`${bad.length ? "✗" : "✓"} managed files match install-state (${installed.size - bad.length}/${installed.size})`);
  if (bad.length) console.log("  Managed Zeron sources must not be edited. Restore them (git checkout -- <file>) or reinstall with \"scripts/zeron-registry.sh add <name> --overwrite\".");
  return bad.length === 0;
}

// The attributes written on a JSX tag that opens at start: what is inside
// braces is dropped, so an attribute of a nested element is not this tag's.
function ownAttributes(text, start) {
  let at = start + /^<\w+/.exec(text.slice(start))[0].length;
  if (text[at] === "<") for (let depth = 0; at < text.length; at++) {
    if (text[at] === "<") depth++;
    else if (text[at] === ">" && --depth === 0) { at++; break; }
  }
  let out = "";
  for (let depth = 0; at < text.length; at++) {
    const char = text[at];
    if (char === "{") { if (depth++ === 0) out += "{"; }
    else if (char === "}") { if (--depth === 0) out += "}"; }
    else if (depth === 0) { if (char === ">") break; out += char; }
    else if (depth === 1 && text.startsWith("false}", at)) out += "false";
  }
  return out;
}

// A list has a search box and a pager; a short table in a drawer, a dialog or
// a card is marked embedded. A list searched elsewhere on its page says so in
// a comment above the tag: "No table search: <why>".
function tables() {
  const bad = [];
  for (const { file, text } of sources()) {
    if (file.startsWith("src/components/ui/") || file.startsWith("src/components/resourceTable/")) continue;
    const at = (index) => `ui/${file}:${text.slice(0, index).split("\n").length}`;
    const base = /import \{([^}]*)\} from "[^"]*components\/ui\/table"|import \{([^}]*)\} from "[^"]*\/ui\/table"/g;
    if (file !== "src/ui-kit/FramedTable.tsx")
      for (const match of text.matchAll(base))
        if (/(^|[\s,])Table\b/.test(match[1] ?? match[2])) bad.push(`${at(match.index)} draws Zeron's Table itself: use ResourceTable, or ui-kit/FramedTable for a table it cannot draw`);
    const raw = readFileSync(join(ui, file), "utf8").split("\n");
    for (const match of text.matchAll(/<ResourceTable\b/g)) {
      const attributes = ownAttributes(text, match.index);
      if (/\bembedded\b/.test(attributes)) continue;
      const line = text.slice(0, match.index).split("\n").length;
      if (!/\bsearch=/.test(attributes) && !/No table search: \S/.test(raw.slice(Math.max(0, line - 4), line).join("\n")))
        bad.push(`${at(match.index)} a list without a search box: pass search, mark a short table embedded, or write "No table search: <why>" above it`);
      if (/\bpagination=\{false\}/.test(attributes)) bad.push(`${at(match.index)} a list without a pager: drop pagination={false}, or mark a short table embedded`);
    }
  }
  for (const line of bad) console.log(`✗ ${line}`);
  if (!bad.length) console.log("✓ every list has the shared look, a search box and a pager");
  return bad.length === 0;
}

function oldTables() {
  const found = [];
  for (const { file, text } of sources()) {
    const antd = [...text.matchAll(/import \{([^}]*)\} from "antd"/g)].some((match) => /(^|[\s,])Table\b(?! as)/.test(match[1]));
    const count = (text.match(/<table\b/g) ?? []).length + (antd ? (text.match(/<Table(?![\w.])/g) ?? []).length : 0);
    if (count && !file.startsWith("src/components/ui/")) found.push([count, file]);
  }
  if (option === "--list") for (const [count, file] of found) console.log(`${count}\tui/${file}`);
  else console.log(found.reduce((sum, [count]) => sum + count, 0));
  return true;
}

// Set outside ui/src: Tailwind's own, the names of Tailwind's default
// theme the console uses, and what Base UI writes on an open popup or panel.
const outside = /^--tw-|^--(spacing|radius-(xs|sm|md|lg|[2-4]?xl)|font-weight-(normal|medium|semibold|bold))$|^--((anchor|available|positioner|popup)-(width|height)|transform-origin|(accordion|collapsible)-panel-height|scroll-area-(corner|thumb)-(width|height))$/;

function vars() {
  const files = sources(), defined = new Set(), used = [];
  for (const { file, text } of files) {
    // `--name: value` in CSS and in an arbitrary class; "--name" as a style key or setProperty's argument in code.
    for (const m of text.matchAll(/(--[\w-]+)(?=\s*:)/g)) defined.add(m[1]);
    if (!file.endsWith(".css")) for (const m of text.matchAll(/["'`](--[\w-]+)["'`]/g)) defined.add(m[1]);
    if (file.endsWith(".css")) for (const m of text.matchAll(/@property\s+(--[\w-]+)/g)) defined.add(m[1]);
    // var(--name) and Tailwind's short form bg-(--name). A name completed at run time (`--chart-${n}`) is left out.
    for (const m of text.matchAll(/(?:\bvar\(\s*|[\w\]]-\((?:[a-z-]+:)?)(--[\w-]+)\s*\)/g)) used.push({ file, name: m[1], line: text.slice(0, m.index).split("\n").length });
  }
  if (!used.length) throw new Error("no var() found in ui/src; the pattern or the directory is wrong");
  const bad = used.filter(({ name }) => !defined.has(name) && !outside.test(name));
  for (const { file, line, name } of bad) console.log(`✗ ui/${file}:${line} ${name} is not defined anywhere in ui/src`);
  console.log(`${bad.length ? "✗" : "✓"} CSS variables in use are defined (${used.length - bad.length}/${used.length})`);
  return bad.length === 0;
}

// The files that define the palette hold the values themselves; a vendor's logo has its own.
const palette = /^src\/(app\.css|theme\/|components\/ui\/|lib\/|components\/VendorLogo\.tsx$)/;

function colors() {
  const counts = [];
  for (const { file, text } of sources()) {
    if (palette.test(file)) continue;
    // A route (#/nodes) is not a colour; in code a hex value stands on its own between quotes, spaces or brackets.
    const hex = file.endsWith(".css") ? /#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3,4})\b(?=[^{}]*[;}])/gi : /(?<=["'`:\s,([])#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3})(?=["'`\s;,)\]])/gi;
    const count = [...text.matchAll(hex)].length + [...text.matchAll(/\b(?:rgb|hsl)a?\(\s*[\d.]|\b(?:oklch|oklab|lab|lch|hwb)\(\s*[\d.]/g)].length;
    if (count) counts.push({ file, count });
  }
  if (option === "--list") for (const { file, count } of counts.sort((a, b) => b.count - a.count)) console.log(`${count}\tui/${file}`);
  else console.log(counts.reduce((sum, { count }) => sum + count, 0));
  return true;
}

// Square corners, circles, pills and the 1-2px ends of a bar or a legend mark are shapes, not the theme's radii.
function radii() {
  const counts = [];
  for (const { file, text } of sources()) {
    if (palette.test(file)) continue;
    const values = [
      ...[...text.matchAll(/border(?:-[a-z]+){0,2}-radius\s*:([^;}]*)/g)].map((m) => m[1]),
      ...[...text.matchAll(/\bborder[A-Za-z]*Radius\s*:\s*(["'`][^"'`]*["'`]|[\d.]+)/g)].map((m) => /^\d/.test(m[1]) ? `${m[1]}px` : m[1]),
      ...[...text.matchAll(/\brounded(?:-[a-z]{1,2})?-\[([^\]]*)\]/g)].map((m) => m[1]),
    ];
    const count = values.filter((value) => [...value.matchAll(/(?<![\w-])([\d.]+)(px|r?em)\b/g)].some(([, n, unit]) => unit !== "px" || (Number(n) > 2 && Number(n) < 99))).length;
    if (count) counts.push({ file, count });
  }
  if (option === "--list") for (const { file, count } of counts.sort((a, b) => b.count - a.count)) console.log(`${count}\tui/${file}`);
  else console.log(counts.reduce((sum, { count }) => sum + count, 0));
  return true;
}

const modes = { managed, vars, colors, radii, tables, oldtables: oldTables };
if (!modes[mode]) { console.error("usage: ui_style_audit.mjs managed | vars | tables | colors [--list] | radii [--list] | oldtables [--list]"); process.exit(2); }
process.exit(modes[mode]() ? 0 : 1);
