import assert from "node:assert/strict";
import { readFileSync, existsSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import ts from "typescript";

test("the SDK's transitive static runtime imports do not reach echarts", () => {
  const src = fileURLToPath(new URL("../src/", import.meta.url));
  const visited = new Set<string>();
  function visit(file: string, chain: string[]) {
    if (visited.has(file)) return;
    visited.add(file);
    const ast = ts.createSourceFile(file, readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true);
    for (const node of ast.statements) {
      if (!ts.isImportDeclaration(node) && !ts.isExportDeclaration(node)) continue;
      if (ts.isImportDeclaration(node)) {
        const clause = node.importClause;
        if (clause?.isTypeOnly) continue;
        const bindings = clause?.namedBindings;
        if (!clause?.name && bindings && ts.isNamedImports(bindings)
          && bindings.elements.length > 0 && bindings.elements.every(e => e.isTypeOnly)) continue;
      } else {
        if (node.isTypeOnly) continue;
        const clause = node.exportClause;
        if (clause && ts.isNamedExports(clause)
          && clause.elements.length > 0 && clause.elements.every(e => e.isTypeOnly)) continue;
      }
      const specifier = node.moduleSpecifier;
      if (!specifier || !ts.isStringLiteral(specifier)) continue;
      const name = specifier.text;
      const path = [...chain, name];
      assert.equal(/^echarts(?:\/|$)/.test(name), false, path.join(" -> "));
      if (!name.startsWith(".") && !name.startsWith("@/")) continue;
      const base = name.startsWith("@/") ? resolve(src, name.slice(2)) : resolve(dirname(file), name);
      if (/\.(css|json|svg)$/.test(base)) continue;
      const target = [base, `${base}.ts`, `${base}.tsx`, `${base}/index.ts`, `${base}/index.tsx`].find(p => existsSync(p) && /\.[cm]?[jt]sx?$/.test(p));
      assert.ok(target, `unresolved static import: ${path.join(" -> ")}`);
      visit(target, path);
    }
  }
  visit(resolve(src, "extensions/sdk.ts"), ["sdk.ts"]);
});
