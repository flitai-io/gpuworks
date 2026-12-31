import assert from "node:assert/strict";
import { test } from "node:test";
import { chartOption, resolveColor } from "../src/theme/chartTheme";
import { colors, mix, sequentialRamp } from "../src/theme/tokens";
import { themeTokens } from "../src/theme/themeTokens";

test("every colour of the console resolves to one a canvas can draw, in both themes", () => {
  for (const mode of ["light", "dark"] as const) {
    for (const value of [...Object.values(colors), ...sequentialRamp, "var(--neutral)"]) {
      assert.match(resolveColor(value, mode), /^(#[0-9a-f]{6}|rgba\(\d+, \d+, \d+, [\d.]+\))$/, `${mode}: ${value}`);
    }
  }
  assert.equal(resolveColor(colors.chartPrimary, "light"), themeTokens.light["chart-1"]);
  assert.equal(resolveColor(colors.chartPrimary, "dark"), themeTokens.dark["chart-1"]);
});

test("a mix has the value the browser gives color-mix()", () => {
  assert.equal(resolveColor(mix("#000000", 50, "#ffffff"), "light"), "#808080");
  assert.equal(resolveColor(mix("#ff9000", 10, "transparent"), "light"), "rgba(255, 144, 0, 0.1)");
  assert.throws(() => resolveColor("var(--no-such-colour)", "light"), /Not a colour/);
});

test("an option is resolved for the theme shown; data and functions are left alone", () => {
  const data = [[1, 2], [2, 3]];
  const formatter = () => `<i style="color:${colors.border}">x</i>`;
  const source = { color: [colors.chartPrimary], tooltip: { formatter }, xAxis: { type: "value" as const }, series: [{ type: "line" as const, name: "plain", data, lineStyle: { color: colors.danger } }] };
  const dark = chartOption(source, "dark") as unknown as typeof source & { tooltip: { backgroundColor: string } };
  assert.deepEqual(dark.color, [themeTokens.dark["chart-1"]]);
  assert.equal(dark.series[0].lineStyle.color, themeTokens.dark["destructive-action"]);
  assert.equal(dark.series[0].name, "plain");
  assert.equal(dark.series[0].data, data);
  assert.equal(dark.tooltip.formatter, formatter);
  assert.equal(dark.tooltip.backgroundColor, themeTokens.dark["surface-popup"], "ECharts' white tooltip is replaced");
  assert.equal("legend" in dark, false, "a part the option leaves out stays out");
  assert.deepEqual(source.color, [colors.chartPrimary], "the caller's option is not changed");
});

test("colour-like names remain identical in legends, series and axis labels", () => {
  const names = ["var(--brand)", "var(--unknown)", "color-mix(example)"];
  const source = {
    legend: { data: names }, xAxis: { type: "category" as const, data: names },
    series: names.map(name => ({ type: "line" as const, name, data: [1] })),
  };
  const result = chartOption(source, "dark") as typeof source;
  assert.deepEqual(result.legend.data, names);
  assert.deepEqual(result.xAxis.data, names);
  assert.deepEqual(result.series.map(series => series.name), names);
});

test("slider, tooltip and axis styles keep explicit fields and receive missing theme colours", () => {
  for (const mode of ["light", "dark"] as const) {
    const { dataZoom, tooltip, xAxis } = chartOption({
      tooltip: { textStyle: { fontSize: 16 } },
      xAxis: [{ nameTextStyle: { padding: 5 } }],
      dataZoom: [{ type: "inside" }, {
        type: "slider", textStyle: { fontWeight: "bold" }, handleStyle: { borderWidth: 2 },
        dataBackground: { lineStyle: { width: 3 } }, selectedDataBackground: { lineStyle: { color: colors.chartTeal } },
      }],
    }, mode);
    const tick = resolveColor(colors.chartTick, mode);
    assert.deepEqual(tooltip, {
      backgroundColor: themeTokens[mode]["surface-popup"], borderColor: resolveColor(colors.border, mode),
      textStyle: { color: resolveColor(colors.ink, mode), fontSize: 16 },
    });
    assert.deepEqual(xAxis, [{ nameTextStyle: { padding: 5, color: tick }, axisLabel: { color: tick } }]);
    assert.ok(Array.isArray(dataZoom));
    assert.deepEqual(dataZoom[0], { type: "inside" });
    const slider = dataZoom[1];
    assert.ok(slider.type === "slider");
    assert.deepEqual(slider.textStyle, { fontWeight: "bold", color: tick });
    assert.deepEqual(slider.dataBackground?.lineStyle, { color: tick, width: 3 });
    assert.deepEqual(slider.selectedDataBackground?.lineStyle, { color: resolveColor(colors.chartTeal, mode) });
    assert.equal(slider.handleStyle?.borderWidth, 2);
    assert.equal(slider.handleStyle?.borderColor, tick);
    assert.equal(slider.moveHandleStyle?.color, tick);
    assert.equal(slider.borderColor, resolveColor(colors.controlBorder, mode));
    assert.equal(slider.fillerColor, resolveColor(mix(colors.chartPrimary, 15, "transparent"), mode));
  }
});
