// Post-processor for ui/src/app.css after `scripts/zeron-registry.sh add`.
// The upstream shadcn CLI writes registry `css` @keyframes into `@theme inline`
// without deduplicating. In Tailwind CSS v4, @keyframes inside @theme are only
// emitted when referenced by an `--animate-*` theme token, so inline-referenced
// animations (such as Zeron Button's spinner-move / spinner-dash) get pruned.
// This helper hoists unreferenced @keyframes out of @theme to top level once.
import { readFileSync, realpathSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

function skipCommentOrString(css, index, endOffset = css.length) {
  const ch = css[index];
  if (ch === "/" && css[index + 1] === "*") {
    const end = css.indexOf("*/", index + 2);
    return end < 0 || end + 2 > endOffset ? endOffset : end + 2;
  }
  if (ch === '"' || ch === "'") {
    for (let i = index + 1; i < endOffset; i++) {
      if (css[i] === "\\") i++;
      else if (css[i] === ch) return i + 1;
    }
    return endOffset;
  }
  return index;
}

function findMatchingBrace(css, openIndex, endOffset = css.length) {
  let depth = 0;
  for (let i = openIndex; i < endOffset; i++) {
    const next = skipCommentOrString(css, i, endOffset);
    if (next !== i) { i = next - 1; continue; }
    if (css[i] === "{") depth++;
    else if (css[i] === "}" && --depth === 0) return i;
  }
  return -1;
}

function findPreludeOpenBrace(css, from, endOffset) {
  for (let i = from; i < endOffset; i++) {
    const next = skipCommentOrString(css, i, endOffset);
    if (next !== i) { i = next - 1; continue; }
    const ch = css[i];
    if (ch === "{") return i;
    if (ch === ";" || ch === "}") return -1;
  }
  return -1;
}

function scanBlocks(css, startOffset = 0, endOffset = css.length) {
  const blocks = [];
  let depth = 0;
  for (let i = startOffset; i < endOffset; i++) {
    const next = skipCommentOrString(css, i, endOffset);
    if (next !== i) { i = next - 1; continue; }
    const ch = css[i];
    if (ch === "{") { depth++; continue; }
    if (ch === "}") { depth = Math.max(0, depth - 1); continue; }
    if (depth !== 0 || ch !== "@") continue;

    const rest = css.slice(i, endOffset);
    if (/^@theme(?![\w-])/i.test(rest)) {
      const open = findPreludeOpenBrace(css, i + 6, endOffset);
      if (open >= 0) {
        const close = findMatchingBrace(css, open, endOffset);
        if (close >= 0) {
          blocks.push({ kind: "theme", start: i, open, close });
          i = close;
          continue;
        }
      }
    }
    const kfMatch = /^@keyframes\s+([\w-]+)(?![\w-])/i.exec(rest);
    if (kfMatch) {
      const open = findPreludeOpenBrace(css, i + kfMatch[0].length, endOffset);
      if (open >= 0) {
        const close = findMatchingBrace(css, open, endOffset);
        if (close >= 0) {
          blocks.push({ kind: "keyframes", name: kfMatch[1], start: i, open, close });
          i = close;
          continue;
        }
      }
    }
  }
  return blocks;
}

function topLevelDeclarationsOnly(css, startOffset, endOffset) {
  let out = "";
  let depth = 0;
  for (let i = startOffset; i < endOffset; i++) {
    const next = skipCommentOrString(css, i, endOffset);
    if (next !== i) {
      if (depth === 0) out += " ";
      i = next - 1;
      continue;
    }
    const ch = css[i];
    if (ch === "{") { depth++; continue; }
    if (ch === "}") { depth = Math.max(0, depth - 1); continue; }
    if (depth === 0) out += ch;
  }
  return out;
}

function referencedThemeAnimations(css, topBlocks) {
  const names = new Set();
  for (const block of topBlocks) {
    if (block.kind !== "theme") continue;
    const decls = topLevelDeclarationsOnly(css, block.open + 1, block.close);
    for (const m of decls.matchAll(/--animate-[\w-]+\s*:\s*([^;]+)(?:;|$)/g)) {
      for (const token of m[1].match(/-?[a-zA-Z_][\w-]*/g) ?? []) names.add(token);
    }
  }
  return names;
}

function trimBlockLead(css, blockStart, minStart) {
  let start = blockStart;
  while (start > minStart && (css[start - 1] === " " || css[start - 1] === "\t")) start--;
  if (start > minStart && css[start - 1] === "\n") {
    start--;
    if (start > minStart && css[start - 1] === "\r") start--;
  }
  return start;
}

function normalizeTopLevelKeyframe(raw, eol) {
  const lines = raw.trim().split(/\r?\n/);
  return lines.map((line, idx) => (idx === 0 ? line.trimStart() : line.replace(/^(?:\t| {1,2})/, ""))).join(eol);
}

export function findUnreferencedThemeKeyframes(css) {
  const topBlocks = scanBlocks(css);
  const referenced = referencedThemeAnimations(css, topBlocks);
  const unreferenced = [];
  for (const block of topBlocks) {
    if (block.kind !== "theme") continue;
    for (const inner of scanBlocks(css, block.open + 1, block.close)) {
      if (inner.kind === "keyframes" && !referenced.has(inner.name)) {
        unreferenced.push(inner.name);
      }
    }
  }
  return unreferenced;
}

export function hoistUnreferencedThemeKeyframes(css) {
  const topBlocks = scanBlocks(css);
  const referenced = referencedThemeAnimations(css, topBlocks);
  const existingTopKeyframes = new Set(
    topBlocks.filter((b) => b.kind === "keyframes").map((b) => b.name),
  );
  const eol = css.includes("\r\n") ? "\r\n" : "\n";
  const removals = [];
  const hoisted = [];

  for (const block of topBlocks) {
    if (block.kind !== "theme") continue;
    for (const inner of scanBlocks(css, block.open + 1, block.close)) {
      if (inner.kind !== "keyframes" || referenced.has(inner.name)) continue;
      removals.push({
        start: trimBlockLead(css, inner.start, block.open + 1),
        end: inner.close + 1,
      });
      if (!existingTopKeyframes.has(inner.name)) {
        existingTopKeyframes.add(inner.name);
        hoisted.push(normalizeTopLevelKeyframe(css.slice(inner.start, inner.close + 1), eol));
      }
    }
  }

  if (!removals.length) return css;

  let out = css;
  for (const r of removals.sort((a, b) => b.start - a.start)) {
    const needsNewline = out[r.end] === "}" && out[r.start - 1] !== "\n";
    out = out.slice(0, r.start) + (needsNewline ? eol : "") + out.slice(r.end);
  }
  if (hoisted.length) {
    const trimmed = out.replace(/\s+$/, "");
    out = `${trimmed}${eol}${eol}${hoisted.join(`${eol}${eol}`)}${eol}`;
  }
  return out;
}

function isMainModule() {
  if (!process.argv[1]) return false;
  try {
    return realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url));
  } catch {
    return false;
  }
}

if (isMainModule()) {
  const file = process.argv[2];
  if (!file) {
    console.error("usage: zeron-app-css.mjs <path-to-app.css>");
    process.exit(2);
  }
  const css = readFileSync(file, "utf8");
  const out = hoistUnreferencedThemeKeyframes(css);
  if (out !== css) {
    writeFileSync(file, out);
    console.error(`zeron-registry: hoisted unreferenced @keyframes out of @theme in ${file}`);
  }
}
