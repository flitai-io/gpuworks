import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { readdirSync, readFileSync } from "node:fs";
import ts from "typescript";
import { createI18n, dom } from "./helpers/dom.ts";
import { I18nextProvider } from "react-i18next";

const { cleanup, render, screen } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { TableAction } = await import("../src/components/resourceTable/TableAction.tsx");
const { ConfirmPopover } = await import("../src/ui-kit/ConfirmPopover.tsx");
afterEach(cleanup);

for (const language of ["zh", "en"] as const) {
  const { i18n } = await createI18n(["common"], language);
  test(`table actions show names on focus, guard disabled controls and confirm before deleting (${language})`, async () => {
    const user = userEvent.setup({ document: dom.window.document });
    let count = 0;
    const choose = () => { count++; };
    render(<I18nextProvider i18n={i18n}>
      <TableAction icon="edit" label="Edit row" onClick={choose} />
      <TableAction label="Set default" onClick={choose} />
      <TableAction icon="up" label="Move up" disabled hint="First row" onClick={choose} />
      <TableAction icon="down" label="Move down" onClick={choose} />
      <ConfirmPopover title="Really?" trigger={<TableAction icon="delete" label="Delete row" />} onConfirm={choose} confirmText="Yes" />
    </I18nextProvider>);
    await user.tab();
    assert.equal((await screen.findByRole("tooltip")).textContent, "Edit row");
    const text = screen.getByRole("button", { name: "Set default" });
    assert.ok(text.classList.contains("text-body") && text.classList.contains("text-fg-brand"));
    assert.equal(!!text.querySelector("svg"), false);
    for (const button of screen.getAllByRole("button", { name: /Move/ })) {
      assert.ok(button.querySelector('[data-slot="button-background"]')?.classList.contains("bg-secondary-action"));
    }
    await user.click(screen.getByRole("button", { name: "Move up" }));
    assert.equal(count, 0);
    await user.click(screen.getByRole("button", { name: "Move down" }));
    assert.equal(count, 1);
    const remove = screen.getByRole("button", { name: "Delete row" });
    assert.ok(remove.classList.contains("text-fg-danger"));
    await user.click(remove);
    assert.equal(count, 1);
    await user.click(await screen.findByRole("button", { name: "Yes" }));
    assert.equal(count, 2);
  });
}

// Check the whole column literal, including nested confirmation triggers.
// Small tables and the separate action renderers have no column declaration.
test("action columns do not use compact text links", () => {
  const root = new URL("../src/pages/", import.meta.url);
  const violations: string[] = [];
  const renderers = new Set(["EntryActions", "StorageBrowseActions", "StorageFileActions", "ModelRowActions", "RowActions", "InstanceRow", "actionsOf", "UploadButton"]);
  for (const file of readdirSync(root, { recursive: true, encoding: "utf8" }).filter(f => f.endsWith(".tsx"))) {
    const source = readFileSync(new URL(file, root), "utf8");
    if (!source.includes("<Button") || !source.includes("link")) continue;
    const tree = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
    const visit = (node: ts.Node, inActions: boolean) => {
      if (ts.isObjectLiteralExpression(node)) {
        inActions ||= node.properties.some(p => ts.isPropertyAssignment(p) && /^(role|key)$/.test(p.name.getText(tree))
          && /^["']actions?["']/.test(p.initializer.getText(tree)));
      }
      if (ts.isFunctionDeclaration(node) || ts.isVariableDeclaration(node)) {
        inActions ||= renderers.has(node.name?.getText(tree) ?? "");
      }
      if (ts.isJsxElement(node) && node.openingElement.tagName.getText(tree) === "TableCell") {
        inActions ||= node.getText(tree).includes("<TableAction");
      }
      if (inActions && ts.isJsxOpeningElement(node) && node.tagName.getText(tree) === "Button") {
        const attrs = node.attributes.getText(tree);
        if (/variant=["']link["']/.test(attrs) && /size=["'](?:xs|sm)["']/.test(attrs)) {
          violations.push(`${file}:${tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1}`);
        }
      }
      ts.forEachChild(node, child => visit(child, inActions));
    };
    visit(tree, false);
  }
  assert.deepEqual(violations, []);
});
