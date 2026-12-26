import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { test } from "node:test";
import ts from "typescript";

// These inputs did not accept a highlighted option on Tab before the migration.
const exceptions = new Map([
  ["nodes/NodePicker.tsx", "Already used the native Combobox keyboard behavior for single and multiple selection."],
  ["pages/images/ImageImportDrawer.tsx", "Free-form archive URLs, with no option list (open=false)."],
  ["pages/networks/AttachNetworkModal.tsx", "Tab leaves the typed interface name intact."],
  ["pages/networks/ManagementNodesTable.tsx", "Tab leaves the network label filter unchanged."],
  ["pages/networks/NetworkTestPanel.tsx", "Tab moves on without adding a test node."],
  ["pages/InstanceRecordPicker.tsx", "Trigger-only record navigation."],
  ["pages/settings/SettingsSearch.tsx", "Moving focus out of settings search must not navigate."],
]);

test("direct Combobox keyboard handlers use selectOnTab", () => {
  const missing: string[] = [];
  for (const path of readdirSync("src", { recursive: true })) {
    if (!path.endsWith(".tsx") || exceptions.has(path)) continue;
    const source = readFileSync("src/" + path, "utf8");
    if (!source.includes("<Combobox") || !source.includes("onKeyDown")) continue;
    const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true);
    function visit(node: ts.Node) {
      if (ts.isJsxAttribute(node) && node.name.getText() === "onKeyDown" &&
          /^Combobox(Chips)?Input$/.test(node.parent.parent.tagName.getText()) &&
          !/\bselectOnTab\s*\(/.test(node.getText())) {
        missing.push(path + ":" + (file.getLineAndCharacterOfPosition(node.getStart()).line + 1));
      }
      ts.forEachChild(node, visit);
    }
    visit(file);
  }
  assert.deepEqual(missing, []);
});
