import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { dom } from "./helpers/dom.ts";
import { installCanvas } from "./helpers/analyticsFixtures.ts";
import { colors } from "../src/theme/tokens";
import { resolveColor } from "../src/theme/chartTheme";

installCanvas(dom);
const { act, cleanup, render, screen } = await import("@testing-library/react");
const { getInstanceByDom } = await import("echarts/core");
afterEach(cleanup);
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const option = (label: string): any => getInstanceByDom(screen.getByRole("img", { name: label }))!.getOption();

test("switching the theme repaints an analytics chart without resetting hidden series or zoom", async () => {
  const { default: EChart } = await import("../src/components/EChart.tsx");
  const { previewColorMode } = await import("../src/theme/colorMode.ts");
  const source = {
    animation: false, legend: {}, dataZoom: [{ type: "inside" as const }],
    xAxis: { type: "category" as const, data: ["a", "b", "c", "d"] }, yAxis: {},
    series: ["one", "two"].map(name => ({ name, type: "line" as const, data: [1, 2, 3, 4], lineStyle: { color: colors.chartPrimary } })),
  };
  const { rerender } = render(<EChart label="trend" height={200} option={source} />);
  const chart = getInstanceByDom(screen.getByRole("img", { name: "trend" }))!;
  assert.equal(option("trend").series[0].symbol, "emptyCircle");
  chart.dispatchAction({ type: "legendUnSelect", name: "two" });
  chart.dispatchAction({ type: "dataZoom", start: 50, end: 100 });
  try {
    for (const mode of ["dark", "light"] as const) {
      act(() => previewColorMode(mode));
      const current = option("trend");
      assert.equal(current.series[0].lineStyle.color, resolveColor(colors.chartPrimary, mode));
      assert.equal(current.series[0].symbol, mode === "dark" ? "circle" : "emptyCircle");
      assert.equal(current.legend[0].selected.two, false);
      assert.equal(current.dataZoom[0].start, 50);
    }
    rerender(<EChart label="trend" height={200} option={{ ...source, series: source.series.slice(0, 1) }} />);
    assert.equal(option("trend").series.length, 1);
  } finally {
    act(() => previewColorMode());
  }
});

