import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";

import { flattenStrings } from "../../scripts/i18n-pipeline.mjs";

// A misspelt placeholder such as "{{detail } }" is shown to the user as written.
test("every placeholder in the locale files is one i18next can fill", () => {
  const root = path.resolve("src/i18n/locales");
  const broken: string[] = [];
  for (const language of fs.readdirSync(root)) {
    for (const file of fs.readdirSync(path.join(root, language)).filter((name) => name.endsWith(".json"))) {
      const strings = flattenStrings(JSON.parse(fs.readFileSync(path.join(root, language, file), "utf8")));
      for (const [key, value] of strings) {
        const rest = value.replace(/\{\{\s*-?\s*[\w.]+\s*(,[^{}]*)?\}\}/g, "");
        if (/\{\s*\{|\}\s+\}/.test(rest)) broken.push(`${language}/${file} ${key}: ${value}`);
      }
    }
  }
  assert.deepEqual(broken, []);
});
