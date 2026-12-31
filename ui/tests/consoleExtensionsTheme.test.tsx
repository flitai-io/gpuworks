import React, { Suspense } from "react";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { createI18n, dom } from "./helpers/dom.ts";
import { I18nextProvider } from "react-i18next";
import { installCanvas } from "./helpers/analyticsFixtures.ts";

Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
installCanvas(dom);
const { i18n, locale } = await createI18n(["analytics"]);
const { act, cleanup, render, screen, waitFor } = await import("@testing-library/react");
const sdk = await import("../src/extensions/sdk.ts");
const { setColorPreference } = await import("../src/theme/colorMode.ts");
const { themeTokens } = await import("../src/theme/themeTokens.ts");
const { lazyEChart } = await import("../src/extensions/LazyEChart.tsx");

afterEach(() => { cleanup(); act(() => setColorPreference("light")); });

test("SDK EChart reserves its height locally, then draws and follows light and dark colours", async () => {
  const option = { animation: false, color: ["var(--chart-1)"], xAxis: { data: ["one"] }, yAxis: {}, series: [{ type: "bar" as const, data: [1] }] };
  const view = render(<I18nextProvider i18n={i18n}><Suspense fallback={<p>page loading</p>}>
    <sdk.EChart height={240} label="overlay chart" option={option} />
  </Suspense></I18nextProvider>);
  assert.equal(Boolean(screen.queryByText("page loading")), false);
  assert.equal(Boolean(screen.queryByRole("img", { name: "overlay chart" })), false);
  assert.equal((view.container.firstElementChild as HTMLElement).style.height, "240px");
  const host = await screen.findByRole("img", { name: "overlay chart" });
  const { getInstanceByDom } = await import("echarts/core");
  await waitFor(() => assert.equal(Boolean(getInstanceByDom(host)), true));
  assert.equal(host.style.height, "240px");
  for (const mode of ["light", "dark", "light"] as const) {
    act(() => setColorPreference(mode));
    assert.deepEqual(getInstanceByDom(host)!.getOption().color, [themeTokens[mode]["chart-1"]]);
  }
});

test("a chart chunk loads only on render and a failed load stays in its chart's space", async () => {
  let calls = 0;
  let reject!: (error: Error) => void;
  const Chart = lazyEChart(() => { calls++; return new Promise((_, fail) => { reject = fail; }); });
  assert.equal(calls, 0);
  const view = render(<I18nextProvider i18n={i18n}><Suspense fallback={<p>page loading</p>}>
    <p>page content</p><Chart height={180} label="broken chart" option={{}} />
  </Suspense></I18nextProvider>);
  assert.equal(calls, 1);
  assert.equal((view.container.lastElementChild as HTMLElement).style.height, "180px");
  await act(async () => reject(new Error("chunk gone")));
  const unavailable = await screen.findByText(locale.analytics.chart.unavailable);
  assert.equal(unavailable.style.height, "180px");
  assert.equal(Boolean(screen.queryByText("page content")), true);
  assert.equal(Boolean(screen.queryByText("page loading")), false);
});

test("a loaded chart's render error reaches the outer error boundary", async () => {
  const error = new Error("chart render failed");
  let caught: unknown;
  class Boundary extends React.Component<React.PropsWithChildren, { failed: boolean }> {
    state = { failed: false };
    static getDerivedStateFromError() { return { failed: true }; }
    componentDidCatch(value: unknown) { caught = value; }
    render() { return this.state.failed ? <p>outer error</p> : this.props.children; }
  }
  const Chart = lazyEChart(async () => ({ default: () => { throw error; } }));
  render(<Boundary><Chart height={180} label="throwing chart" option={{}} /></Boundary>);
  assert.equal(Boolean(await screen.findByText("outer error")), true);
  assert.equal(caught, error);
  assert.equal(Boolean(screen.queryByText(locale.analytics.chart.unavailable)), false);
});

test("an overlay page that paints for itself redraws in the new mode's colours on a switch", () => {
  const painted: unknown[] = [];
  function OverlayChart() {
    const mode = sdk.useColorMode();
    sdk.useEffect(() => {
      painted.push(sdk.chartOption({ color: ["var(--chart-1)"], series: [] }, mode).color);
    }, [mode]);
    return <output>{mode}</output>;
  }
  render(<OverlayChart />);
  assert.equal(screen.getByRole("status").textContent, "light");
  act(() => setColorPreference("dark"));
  assert.equal(screen.getByRole("status").textContent, "dark");
  assert.deepEqual(painted, [[themeTokens.light["chart-1"]], [themeTokens.dark["chart-1"]]]);
});
