import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { generate, parse, walk } from "css-tree";

test("global tag colors and margins never outrank page rules, and text links default to brand blue", () => {
  const root = new URL("../src/", import.meta.url);
  const problems: string[] = [];
  let linkDefault = "";
  for (const file of fs.readdirSync(root, { recursive: true }) as string[]) {
    if (!file.endsWith(".css")) continue;
    const css = parse(fs.readFileSync(new URL(file, root), "utf8"));
    walk(css, {
      visit: "Rule",
      enter(rule) {
        // Any unlayered page rule and any utility outranks the base layer.
        const inBase = this.atrule?.name === "layer" && this.atrule.prelude != null && generate(this.atrule.prelude) === "base";
        if (rule.prelude.type !== "SelectorList") return;
        const defaults = rule.block.children.filter(d => d.type === "Declaration" && /^(color|margin(?:-.+)?)$/i.test(d.property));
        if (defaults.isEmpty) return;
        for (const selector of rule.prelude.children) {
          // Look through :where() and :is(), but exclusions and descendants
          // in :not() and :has() do not scope the rule to a component.
          let scoped = false;
          const tags = new Set<string>();
          walk(selector, node => {
            if (node.type === "PseudoClassSelector" && ["not", "has"].includes(node.name)) return walk.skip;
            if (node.type === "ClassSelector" || node.type === "IdSelector" ||
              (node.type === "AttributeSelector" && node.name.name.startsWith("data-"))) scoped = true;
            if (node.type === "TypeSelector" && node.name !== "*") tags.add(node.name.toLowerCase());
          });
          if (scoped || !tags.size) continue;
          const zero = selector.children.toArray().every(part => part.type === "Combinator" ||
            (part.type === "PseudoClassSelector" && part.name === "where"));
          const color = defaults.toArray().find(d => d.type === "Declaration" && d.property === "color");
          if (inBase && tags.has("a") && color?.type === "Declaration") linkDefault = generate(color.value);
          if (!inBase && (!zero || tags.has("a") && color)) problems.push(file + " " + generate(selector));
        }
      },
    });
  }
  assert.deepEqual(problems, []);
  assert.equal(linkDefault, "var(--fg-brand)");
});
