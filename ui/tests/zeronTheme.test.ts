import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { runInNewContext } from "node:vm";
import { test } from "node:test";
import { compile } from "tailwindcss";
import { findUnreferencedThemeKeyframes, hoistUnreferencedThemeKeyframes } from "../../scripts/zeron-app-css.mjs";

const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
const boot = html.match(/<script>([\s\S]*?)<\/script>/)?.[1];
assert.ok(boot);
function initialize(values: Record<string, string>, unavailable = false) {
  const documentElement = { dataset: {} as Record<string, string>, style: {} as Record<string, string>, classList: { toggle() {} } };
  runInNewContext(boot!, {
    document: { documentElement },
    localStorage: { getItem: (key: string) => {
      if (unavailable) throw new Error("Storage unavailable");
      return values[key] ?? null;
    } },
  });
  return documentElement;
}
test("dark preview requires explicit opt-in before application modules load", () => {
  assert.equal(initialize({ "gpuworks.theme": "dark" }).dataset.theme, "light");
  const dark = initialize({ "gpuworks.themePreview": "1", "gpuworks.theme": "dark" });
  assert.equal(dark.dataset.theme, "dark");
  assert.equal(dark.style.colorScheme, "dark");
  assert.ok(html.indexOf(boot!) < html.indexOf('type="module"'));
});
test("unavailable storage and invalid preferences retain the public light theme", () => {
  assert.equal(initialize({}, true).dataset.theme, "light");
  assert.equal(initialize({ "gpuworks.themePreview": "1", "gpuworks.theme": "invalid" }).dataset.theme, "light");
});

// The Zeron CLI writes the CSS variables into app.css; charts read
// the same values from zeron.generated.ts. Both come from one pinned Zeron
// commit, so they must agree, and the CSS must stay within the browser floor.
const css = readFileSync(new URL("../src/app.css", import.meta.url), "utf8");
const { zeronTokens } = await import("../src/theme/zeron.generated.ts");
function block(selector: string) {
  const body = css.match(new RegExp(`\\n${selector.replace(".", "\\.")} \\{([\\s\\S]*?)\\n\\}`))?.[1];
  assert.ok(body, `app.css has a ${selector} block`);
  return Object.fromEntries([...body.matchAll(/(--[\w-]+):\s*([^;]+);/g)].map(([, k, v]) => [k.slice(2), v.trim().replace(/#[0-9a-fA-F]{3,8}\b/g, (h) => h.toLowerCase())]));
}
test("app.css and the TS tokens carry the same values in both modes", () => {
  for (const [selector, mode] of [[":root", "light"], [".dark", "dark"]] as const) {
    const declared = block(selector);
    const expected = zeronTokens[mode] as Record<string, string>;
    const mismatched = Object.keys(expected).filter((key) => declared[key] !== expected[key]);
    assert.deepEqual(mismatched, [], `${mode}: ${mismatched.slice(0, 5).join(", ")}`);
  }
});
test("app.css uses no light-dark(): the console supports Chrome 121 and Firefox 123", () => {
  assert.equal(css.includes("light-dark("), false);
});
test("the root carries exactly one theme class, so the operating system never decides", () => {
  for (const [values, expected] of [
    [{ "gpuworks.themePreview": "1", "gpuworks.theme": "dark" }, ["dark"]],
    [{}, ["light"]],
  ] as const) {
    const documentElement = { dataset: {} as Record<string, string>, style: {} as Record<string, string>, classList: { added: [] as string[], toggle(name: string, on: boolean) { if (on) this.added.push(name); } } };
    runInNewContext(boot!, { document: { documentElement }, localStorage: { getItem: (key: string) => (values as Record<string, string>)[key] ?? null } });
    assert.deepEqual(documentElement.classList.added, [...expected]);
  }
});

test("button loading spinner keyframes are defined once at top level outside @theme", () => {
  for (const name of ["spinner-move", "spinner-dash"]) {
    const matches = [...css.matchAll(new RegExp(`@keyframes\\s+${name}(?![\\w-])`, "g"))];
    assert.equal(matches.length, 1, `expected exactly one @keyframes ${name} in app.css, found ${matches.length}`);
    let depth = 0;
    for (const ch of css.slice(0, matches[0].index)) {
      if (ch === "{") depth++;
      else if (ch === "}") depth--;
    }
    assert.equal(depth, 0, `@keyframes ${name} must live at top level outside @theme so Tailwind v4 emits it`);
  }
});

test("compiled Tailwind CSS emits button loading spinner keyframes", async () => {
  const root = fileURLToPath(new URL("../", import.meta.url));
  const src = join(root, "src");
  const compiled = await compile(css, {
    base: src,
    loadStylesheet: async (id: string, base: string) => {
      const packages: Record<string, string> = {
        tailwindcss: "tailwindcss/index.css",
        "tw-animate-css": "tw-animate-css/dist/tw-animate.css",
      };
      const path = id.startsWith(".") ? join(base, id) : join(root, "node_modules", packages[id] ?? id);
      return { path, base: dirname(path), content: readFileSync(path, "utf8") };
    },
  });
  const built = compiled.build(["inline-flex", "size-4"]);
  assert.match(built, /@keyframes\s+spinner-move\s*\{\s*to\s*\{[^}]*stroke-dashoffset:\s*-100[^}]*\}\s*\}/);
  assert.match(built, /@keyframes\s+spinner-dash\s*\{\s*0%,\s*(?:100%|to)\s*\{[^}]*stroke-dasharray:\s*15 85[^}]*\}\s*50%\s*\{[^}]*stroke-dasharray:\s*40 60[^}]*\}\s*\}/);
});

test("app.css @theme blocks contain no @keyframes without an --animate-* token", () => {
  assert.deepEqual(findUnreferencedThemeKeyframes(css), []);
});

test("hoistUnreferencedThemeKeyframes lifts and deduplicates unreferenced @theme keyframes while preserving --animate-* ones", () => {
  const sample = `@theme inline {
  --color-brand: var(--brand);
  --animate-wiggle: wiggle 1s ease-in-out infinite;
  @keyframes wiggle {
    50% { transform: rotate(3deg); }
  }
  @keyframes spinner-move {
  to {
    stroke-dashoffset: -100;
    }
  }
  @keyframes shimmer {
    to { background-position: 100% 0; }
  }
  --fg-default: var(--fg-default);
  @keyframes spinner-move {
  to {
    stroke-dashoffset: -100;}}
  @keyframes spinner-dash {
  0%, 100% {
    stroke-dasharray: 15 85;}
  50% {
    stroke-dasharray: 40 60;}}}

:root {
  --brand: #0060D2;
}

@keyframes shimmer {
  0% { background-position: 0% 0; }
  100% { background-position: 100% 0; }
}
`;
  assert.deepEqual(findUnreferencedThemeKeyframes(sample), ["spinner-move", "shimmer", "spinner-move", "spinner-dash"]);
  const fixed = hoistUnreferencedThemeKeyframes(sample);
  assert.deepEqual(findUnreferencedThemeKeyframes(fixed), []);
  // Referenced theme keyframe stays inside @theme inline
  assert.match(fixed, /@theme inline \{[\s\S]*@keyframes wiggle \{[\s\S]*\n\}/);
  assert.match(fixed, /--color-brand:\s*var\(--brand\);/);
  assert.match(fixed, /--fg-default:\s*var\(--fg-default\);/);
  // Existing top-level keyframe is deduplicated without adding a second copy
  assert.equal([...fixed.matchAll(/@keyframes\s+shimmer(?![\w-])/g)].length, 1);
  // Hoisted keyframes appear once each at top level with bodies intact and balanced braces
  assert.match(fixed, /@keyframes\s+spinner-move\s*\{[\s\S]*stroke-dashoffset:\s*-100/);
  assert.match(fixed, /@keyframes\s+spinner-dash\s*\{[\s\S]*stroke-dasharray:\s*15 85[\s\S]*stroke-dasharray:\s*40 60/);
  for (const name of ["spinner-move", "spinner-dash"]) {
    const hits = [...fixed.matchAll(new RegExp(`@keyframes\\s+${name}(?![\\w-])`, "g"))];
    assert.equal(hits.length, 1, `expected one ${name}`);
    let depth = 0;
    for (const ch of fixed.slice(0, hits[0].index)) { if (ch === "{") depth++; else if (ch === "}") depth--; }
    assert.equal(depth, 0, `${name} should be at top level`);
  }
  let balance = 0;
  for (const ch of fixed) { if (ch === "{") balance++; else if (ch === "}") balance--; assert.ok(balance >= 0); }
  assert.equal(balance, 0);
  // Idempotent on second run
  assert.equal(hoistUnreferencedThemeKeyframes(fixed), fixed);
});

test("hoistUnreferencedThemeKeyframes handles CRLF, cross-@theme references, and trailing-semicolon-free --animate-*", () => {
  const crlf = [
    "@theme {",
    "  --animate-cross: cross-fade 1s linear",
    "}",
    "@theme inline {",
    '  --note: "--animate-fake: fake-kf 1s;";',
    "  @keyframes cross-fade { to { opacity: 0; } }",
    "  @keyframes fake-kf { to { opacity: 1; } }",
    "}",
    "",
  ].join("\r\n");
  assert.deepEqual(findUnreferencedThemeKeyframes(crlf), ["fake-kf"]);
  const fixed = hoistUnreferencedThemeKeyframes(crlf);
  assert.deepEqual(findUnreferencedThemeKeyframes(fixed), []);
  assert.equal(fixed.includes("\r\r"), false, "no orphan carriage returns");
  assert.equal(/(?<!\r)\n/.test(fixed), false, "CRLF preserved throughout");
  assert.match(fixed, /@keyframes cross-fade/);
  assert.match(fixed, /@keyframes fake-kf \{ to \{ opacity: 1; \} \}/);
  assert.equal(hoistUnreferencedThemeKeyframes(fixed), fixed);
});
