import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { runInNewContext } from "node:vm";
import { execFileSync } from "node:child_process";
import { test } from "node:test";
import { compile } from "tailwindcss";
import { findUnreferencedThemeKeyframes, hoistUnreferencedThemeKeyframes } from "../../scripts/zeron-app-css.mjs";
import { JSDOM } from "jsdom";

const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
const boot = html.match(/<script>([\s\S]*?)<\/script>/)?.[1];
assert.ok(boot);
function initialize(choice: string | null, { unavailable = false, systemDark = false, platform = "" } = {}) {
  const classes = new Set<string>();
  const documentElement = { dataset: {} as Record<string, string>, style: {} as Record<string, string>, classList: { toggle(name: string, on: boolean) { if (on) classes.add(name); } } };
  runInNewContext(boot!, {
    document: { documentElement },
    matchMedia: () => ({ matches: systemDark }),
    localStorage: { getItem: (key: string) => {
      if (unavailable) throw new Error("Storage unavailable");
      return key === "gpuworks.theme" ? choice : key === "gpuworks.theme-default" ? platform : null;
    } },
  });
  return { theme: documentElement.dataset.theme, scheme: documentElement.style.colorScheme, classes: [...classes] };
}
const LIGHT = { theme: "light", scheme: "light", classes: ["light"] };
const DARK = { theme: "dark", scheme: "dark", classes: ["dark"] };
test("the chosen theme is set before the application loads, with exactly one theme class", () => {
  assert.deepEqual(initialize("dark"), DARK);
  assert.deepEqual(initialize("light", { systemDark: true }), LIGHT);
  assert.deepEqual(initialize("system"), LIGHT);
  assert.deepEqual(initialize("system", { systemDark: true }), DARK);
  assert.ok(html.indexOf(boot!) < html.indexOf('type="module"'));
});
test("first paint prefers a valid personal choice over the platform and otherwise follows its default", () => {
  assert.deepEqual(initialize(null, { platform: "dark" }), DARK);
  assert.deepEqual(initialize("obsolete", { platform: "system", systemDark: true }), DARK);
  assert.deepEqual(initialize("light", { platform: "dark" }), LIGHT);
  assert.deepEqual(initialize("system", { platform: "dark" }), LIGHT);
  assert.deepEqual(initialize(null, { platform: "invalid", systemDark: true }), LIGHT);
});
test("the platform's theme colour from the last visit is set before the application loads", () => {
  const documentElement = { dataset: {} as Record<string, string>, style: {}, classList: { toggle() {} } };
  runInNewContext(boot!, { document: { documentElement }, matchMedia: () => ({ matches: false }), localStorage: { getItem: (key: string) => key === "gpuworks.theme-color" ? "amber" : null } });
  assert.equal(documentElement.dataset.themeColor, "amber");
});
test("an obsolete cache entry cannot set a theme colour before branding loads", () => {
  const documentElement = { dataset: {} as Record<string, string>, style: {}, classList: { toggle() {} } };
  runInNewContext(boot!, { document: { documentElement }, localStorage: { getItem: () => "constructor" } });
  assert.equal(documentElement.dataset.themeColor, undefined);
});
test("without a choice, with an unknown one or without storage the page is light, whatever the system uses", () => {
  assert.deepEqual(initialize(null, { systemDark: true }), LIGHT);
  assert.deepEqual(initialize("invalid", { systemDark: true }), LIGHT);
  assert.deepEqual(initialize("dark", { unavailable: true, systemDark: true }), LIGHT);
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

// palette.json is the one place for the console's own colours: the stylesheet is
// generated from it, and it may only replace variables Zeron has.
test("the console's greys are generated from palette.json and replace existing variables", async () => {
  execFileSync(process.execPath, [new URL("../../scripts/generate-theme-palette.mjs", import.meta.url).pathname, "--check"]);
  const { gray, chart } = JSON.parse(readFileSync(new URL("../src/theme/palette.json", import.meta.url), "utf8"));
  for (const mode of ["light", "dark"] as const) {
    assert.deepEqual(Object.keys({ ...gray[mode], ...chart[mode] }).filter((name) => !(name in zeronTokens[mode])), [], mode);
  }
  const main = readFileSync(new URL("../src/main.tsx", import.meta.url), "utf8");
  assert.ok(main.indexOf("./app.css") < main.indexOf("./theme/palette.generated.css"), "loaded after Zeron's values, so it wins");
});

// Let CSS normalise hex and both rgb() syntaxes. A translucent foreground
// must be composited over its fill before computing relative luminance.
const paletteDocument = new JSDOM("").window.document;
function channels(value: string) {
  const { style } = paletteDocument.createElement("span");
  style.color = value;
  const match = style.color.match(/^rgba?\((.+)\)$/);
  assert.ok(match, `Unknown palette colour: ${value}`);
  const [r, g, b, alpha = 1] = match[1].split(",").map(Number);
  return { rgb: [r, g, b], alpha };
}

function contrast(text: string, fill: string) {
  const foreground = channels(text);
  const background = channels(fill);
  assert.equal(background.alpha, 1, `A translucent fill needs a backing surface: ${fill}`);
  const painted = foreground.rgb.map((v, i) => foreground.alpha * v + (1 - foreground.alpha) * background.rgb[i]);
  const luminance = (rgb: number[]) => rgb.map(v => v / 255)
    .map((v) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
  const [x, y] = [luminance(painted), luminance(background.rgb)];
  const ratio = (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
  assert.ok(Number.isFinite(ratio), `Invalid contrast: ${text} on ${fill}`);
  return ratio;
}

test("rgb text matching its background fails contrast, including transparent text", () => {
  assert.equal(contrast("rgb(23 26 31)", "#171a1f"), 1);
  assert.equal(contrast("rgb(23, 26, 31)", "#171a1f"), 1);
  assert.equal(contrast("rgb(255 255 255 / 0)", "#171a1f"), 1);
  assert.throws(() => contrast("invalid", "#171a1f"), /Unknown palette colour/);
});

test("text and buttons are readable in every theme colour, in both themes", () => {
  const { gray, themeColors } = JSON.parse(readFileSync(new URL("../src/theme/palette.json", import.meta.url), "utf8"));
  const names = Object.keys(themeColors.sky.light);
  const low: string[] = [];
  for (const [id, color] of Object.entries<Record<"light" | "dark", Record<string, string>>>(themeColors)) for (const mode of ["light", "dark"] as const) {
    const c = color[mode], g = gray[mode];
    assert.deepEqual(Object.keys(c), names, `${id} ${mode} sets the same variables`);
    const surfaces = mode === "light" ? ["#ffffff", g["surface-base"], g["surface-raised"]] : [g["surface-base"], g["surface-floating"], g["surface-raised"], g["surface-overlay"], g["surface-top"]];
    const pairs = [[g["fg-subtle"], c["brand-soft"]], [c["fg-on-primary-action"], c["primary-action-active"]], [c["fg-on-primary-action"], c["primary-action"]], [c["fg-on-primary-action"], c["primary-action-hover"]], [c["fg-on-brand"], c.brand], ...[...surfaces, c["brand-soft"]].map((s) => [c["fg-brand"], s])];
    for (const [text, fill] of pairs) {
      const ratio = contrast(text, fill);
      if (ratio < 4.5) low.push(`${id} ${mode}: ${text} on ${fill} ${ratio.toFixed(2)}`);
    }
  }
  assert.deepEqual(low, []);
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
