import assert from "node:assert/strict";
import { test } from "node:test";
import { createI18n } from "./helpers/dom.ts";

// The app codes whose text counts something read in the singular for one in
// English (their _one form) and in the plural otherwise; Chinese, which has
// no plural forms, reads the code's own text for every count.

const { APIError, apiErrorText } = await import("../src/apiError.ts");

const cases: [string, Record<string, unknown>][] = [
  ["APP_FILE_INVALID", {}],
  ["APP_SPEC_UNRESOLVED", { first: "APP_FIELD_REQUIRED" }],
  ["APP_JOB_PARAMS_INVALID", {}],
  ["APP_PAGE_PARAMS_INVALID", {}],
  ["APP_INSTANCES_LACK_STORAGE", { app: "hello", instances: "hello" }],
];

test("English counts one problem in the singular and more in the plural", async () => {
  const { i18n, locale } = await createI18n(["apps"], "en");
  const t = i18n.getFixedT("en", "common");
  const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
  for (const [code, params] of cases) {
    const one = apiErrorText(t, new APIError(code, { ...params, count: 1 }, "fallback", 422));
    assert.equal(one, fill(locale.common.apiError[`${code}_one`], { ...params, count: 1 }), code);
    assert.doesNotMatch(one, /\b1 problems\b|instances hello have/, code);
    const three = apiErrorText(t, new APIError(code, { ...params, count: 3 }, "fallback", 422));
    assert.equal(three, fill(locale.common.apiError[code], { ...params, count: 3 }), code);
  }
});

test("Chinese reads the code's own text whatever the count", async () => {
  const { i18n, locale } = await createI18n(["apps"], "zh");
  const t = i18n.getFixedT("zh", "common");
  const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
  for (const [code, params] of cases) {
    for (const count of [1, 2]) {
      assert.equal(apiErrorText(t, new APIError(code, { ...params, count }, "fallback", 422)), fill(locale.common.apiError[code], { ...params, count }), `${code} ${count}`);
    }
  }
});
