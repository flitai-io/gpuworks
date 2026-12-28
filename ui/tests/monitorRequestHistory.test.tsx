import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { fillDateTimeRange, openDateTimeRange, rangeInputs, rangeTrigger } from "./helpers/dateTimeRange.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
for (const name of ["AbortController", "AbortSignal"] as const) Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
const { i18n, locale } = await createI18n(["monitoring", "common", "dateRange"]);
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const { default: RequestHistory } = await import("../src/pages/monitor/RequestHistory.tsx");
const original = api.monitorRequests;
const label = (locale.monitoring as { requests: { timeRange: string } }).requests.timeRange;

afterEach(() => { cleanup(); api.monitorRequests = original; });
after(() => closeChannels());

test("requests follow the page's range until one is applied, and again once it is cleared", async () => {
  const asked: { from?: number; to?: number; range?: string }[] = [];
  api.monitorRequests = (async (_id: number, query: { from?: number; to?: number; range?: string }) => {
    asked.push({ from: query.from, to: query.to, range: query.range });
    return { requests: [], next_cursor: "", from_ms: 1, to_ms: 2, range_total: 0 };
  }) as unknown as typeof api.monitorRequests;
  const rows = () => {};
  render(<I18nextProvider i18n={i18n}><RequestHistory deploymentId={1} range="6h" apiKey={0} instance="" replicas={{} as never} onRows={rows} /></I18nextProvider>);
  await waitFor(() => assert.deepEqual(asked, [{ from: undefined, to: undefined, range: "6h" }]));

  const [from, to] = rangeInputs(await openDateTimeRange(label)).map((input) => new Date(input.value.replace(" ", "T")).getTime());
  assert.equal(to - from, 6 * 3_600_000, "opens at the page's range");
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  await waitFor(() => assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true));
  assert.equal(asked.length, 1, "opening and cancelling ask for nothing");

  await fillDateTimeRange(label, "2026-10-05 08:00", "2026-10-05 09:15");
  const picked = { from: new Date("2026-10-05T08:00").getTime(), to: new Date("2026-10-05T09:15").getTime(), range: "6h" };
  await waitFor(() => assert.deepEqual(asked.at(-1), picked));
  assert.equal((await rangeTrigger(label)).textContent, "2026-10-05 08:00 – 2026-10-05 09:15");

  await openDateTimeRange(label);
  fireEvent.click(screen.getByRole("button", { name: "Clear" }));
  await waitFor(() => assert.deepEqual(asked.at(-1), { from: undefined, to: undefined, range: "6h" }));
  assert.equal(asked.length, 3);
});
