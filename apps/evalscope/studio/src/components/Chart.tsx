import * as echarts from "echarts/core";
import type { EChartsCoreOption } from "echarts/core";
import { BarChart, RadarChart } from "echarts/charts";
import { AriaComponent, GridComponent, LegendComponent, RadarComponent, TooltipComponent } from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";
import ReactEChartsCore from "echarts-for-react/lib/core";
import { useColorScheme } from "../theme";

echarts.use([
  BarChart,
  RadarChart,
  GridComponent,
  TooltipComponent,
  LegendComponent,
  RadarComponent,
  AriaComponent,
  CanvasRenderer,
]);

type SeriesLike = { type?: string; name?: string };

function seriesOf(option: EChartsCoreOption): SeriesLike[] {
  const s = (option as { series?: SeriesLike | SeriesLike[] }).series;
  return Array.isArray(s) ? s : s ? [s] : [];
}

/**
 * echarts wrapper (canvas). Under vitest jsdom has no canvas, so it renders a
 * labelled placeholder that still exposes what the chart would draw
 * (`data-chart`, `data-series`, `data-series-names`) for assertions.
 */
export function Chart({
  option,
  ariaLabel,
  height = 320,
}: {
  option: EChartsCoreOption;
  ariaLabel: string;
  height?: number;
}) {
  const scheme = useColorScheme();
  const series = seriesOf(option);
  if (import.meta.env.MODE === "test") {
    return (
      <div
        role="img"
        aria-label={ariaLabel}
        data-chart={series[0]?.type ?? ""}
        data-series={series.length}
        data-series-names={series.map((s) => s.name ?? "").join("|")}
        style={{ height }}
      />
    );
  }
  const merged: EChartsCoreOption = {
    aria: { enabled: true },
    backgroundColor: "transparent",
    textStyle: scheme === "dark" ? { color: "#d0d3d6" } : {},
    ...option,
  };
  return (
    <div role="img" aria-label={ariaLabel}>
      <ReactEChartsCore
        echarts={echarts}
        option={merged}
        notMerge
        lazyUpdate
        opts={{ renderer: "canvas" }}
        style={{ height, width: "100%" }}
      />
    </div>
  );
}
