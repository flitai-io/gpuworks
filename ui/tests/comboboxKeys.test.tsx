import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { test } from "node:test";
import { keepChoiceOnEscape } from "../src/ui-kit/comboboxKeys";

// These search and go somewhere; they hold no choice that Escape could erase.
const searches = ["pages/InstanceRecordPicker.tsx", "pages/settings/SettingsSearchBox.tsx"];

test("every combobox that holds a choice keeps it on Escape", () => {
  const root = new URL("../src/", import.meta.url);
  const inputs = readdirSync(root, { recursive: true, encoding: "utf8" })
    .filter((file) => file.endsWith(".tsx") && !file.startsWith("components/ui/"))
    .map((file) => ({ file, tags: readFileSync(new URL(file, root), "utf8").split(/<Combobox(?:Chips)?Input\b/).slice(1) }))
    .filter(({ tags }) => tags.length > 0);
  assert.ok(inputs.length >= 7, `only ${inputs.length} files were found`);
  const bare = inputs.filter(({ tags }) => tags.some((tag) => !tag.split("/>")[0].includes("keepChoiceOnEscape"))).map(({ file }) => file);
  assert.deepEqual(bare.sort(), searches);
});

test("only Escape with the list closed is kept from the combobox", () => {
  const stopped = (key: string, expanded: string) => {
    let calls = 0;
    keepChoiceOnEscape({ key, currentTarget: { getAttribute: () => expanded }, preventBaseUIHandler: () => { calls++; } } as never);
    return calls === 1;
  };
  assert.equal(stopped("Escape", "false"), true);
  assert.equal(stopped("Escape", "true"), false, "an open list still closes");
  assert.equal(stopped("Backspace", "false"), false);
});
