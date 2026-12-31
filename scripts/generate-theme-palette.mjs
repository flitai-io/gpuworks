// Writes the console's own colours (ui/src/theme/palette.json) as the CSS
// variables that replace Zeron's: node scripts/generate-theme-palette.mjs [--check]
import { readFileSync, writeFileSync } from "node:fs";

const theme = new URL("../ui/src/theme/", import.meta.url);
const { gray, chart, themeColors } = JSON.parse(readFileSync(new URL("palette.json", theme), "utf8"));
const block = (selector, values) => `${selector} {\n${Object.entries(values).map(([name, value]) => `  --${name}: ${value};\n`).join("")}}\n`;
// Zeron draws solid control borders for people who ask for more contrast; keep them solid.
const contrast = (mode) => ({ input: mode.neutral, "input-hover": mode["fg-neutral-status"] });
// The first theme colour is the default; the others apply by data-theme-color on the root (theme/themeColor.ts).
const [[, standard], ...others] = Object.entries(themeColors);
// Log links are always drawn on a dark background.
const onDark = (color) => ({ "fg-brand-on-dark": color.dark["fg-brand"] });
// The triangle is the first path in both versions of the original wordmark.
function originalMark(suffix) {
  const file = new URL(`../../public/assets/gpuworks-wordmark${suffix}.svg`, theme);
  const mark = readFileSync(file, "utf8").match(/<path\b[^>]*\bfill="(#[\da-f]{6})"/i);
  if (!mark) throw new Error(`Missing wordmark colour in ${file.pathname}`);
  return mark[1];
}
// In other dark themes use the midpoint of the two fills, rounded down per sRGB channel.
function darkMark({ light, dark }) {
  return "#" + [1, 3, 5].map((offset) => {
    const channel = ({ brand }) => parseInt(brand.slice(offset, offset + 2), 16);
    return Math.floor((channel(light) + channel(dark)) / 2).toString(16).padStart(2, "0");
  }).join("");
}
const css = [
  "/* Generated from palette.json by scripts/generate-theme-palette.mjs. Do not edit. */\n",
  block(":root", { ...gray.light, ...chart.light, ...standard.light, ...onDark(standard), "logo-mark": originalMark("") }),
  block(".dark", { ...gray.dark, ...chart.dark, ...standard.dark, "logo-mark": originalMark("-dark") }),
  ...others.flatMap(([id, color]) => [
    block(`:root[data-theme-color="${id}"]`, { ...color.light, ...onDark(color), "logo-mark": color.light.brand }),
    block(`.dark[data-theme-color="${id}"]`, { ...color.dark, "logo-mark": darkMark(color) }),
  ]),
  `@media (prefers-contrast: more) {\n${(block(":root", contrast(gray.light)) + block(".dark", contrast(gray.dark))).replace(/^(?=.)/gm, "  ")}}\n`,
].join("");
const index = new URL("../../index.html", theme);
const html = readFileSync(index, "utf8");
const ids = /const themeColorIds = \[.*?\];/;
if (!ids.test(html)) throw new Error("Missing themeColorIds in ui/index.html");
const boot = html.replace(ids, `const themeColorIds = ${JSON.stringify(Object.keys(themeColors))};`);
for (const [file, content] of [[new URL("palette.generated.css", theme), css], [index, boot]]) {
  if (!process.argv.includes("--check")) writeFileSync(file, content);
  else if (readFileSync(file, "utf8") !== content) throw new Error(`Stale ${file.pathname}: run node scripts/generate-theme-palette.mjs`);
}
