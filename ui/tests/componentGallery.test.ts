// A shared component without a sample is one an upgrade changes unseen, so
// each of them has to be drawn on the gallery page (tests/browser/gallery).
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import test from "node:test";

const files = (path: string) => readdirSync(new URL(path, import.meta.url), { recursive: true, encoding: "utf8" });
const gallery = files("./browser/gallery/").filter((file) => file.endsWith(".tsx"))
  .map((file) => readFileSync(new URL(`./browser/gallery/${file}`, import.meta.url), "utf8")).join("\n");

// Drawn as part of another sample: what they are, and in which.
const inside = new Map([
  ["components/ui/calendar", "the calendar of DateTimeRange"],
  ["components/ui/data-grid/data-grid-calendar", "the calendar itself, which components/ui/calendar re-exports"],
  ["components/ui/tooltip-motion-popup", "the popup of tooltip"],
  ["ui-kit/ColumnFilter", "the filter of ResourceTable's columns"],
  ["ui-kit/SearchField", "the search box of ResourceTable"],
]);

test("every Zeron component and ui-kit control has a sample in the gallery", () => {
  const components = ["components/ui", "ui-kit"].flatMap((dir) => files(`../src/${dir}/`)
    .filter((file) => file.endsWith(".tsx")).map((file) => `${dir}/${file.replace(/(\/index)?\.tsx$/, "")}`));
  assert.ok(components.length > 50, `only ${components.length} components were found`);
  const drawn = (name: string) => new RegExp(`"@/${name}(\\.tsx)?"`).test(gallery);
  assert.deepEqual(components.filter((name) => !drawn(name) && !inside.has(name)), [], "add a <Sample> for these");
  assert.deepEqual([...inside.keys()].filter((name) => !components.includes(name)), [], "these are gone; drop them from the list");
  assert.ok(drawn("components/resourceTable/ResourceTable"));
});

test("the gallery page is drawn in the console's light theme", () => {
  assert.match(readFileSync(new URL("./browser/gallery/index.html", import.meta.url), "utf8"), /<html[^>]*class="light"/);
});

test("the gallery renders a slider and step indicators inside their samples", () => {
  assert.match(gallery, /<Sample id="slider\/levels">\s*<Slider\b/);
  assert.match(gallery, /<Sample id="stepper\/progress">\s*<Stepper\b[^]*?<StepperIndicator\b/);
});
