import { useTranslation } from "react-i18next";
import type { LengthReport } from "../../api/types";
import { Chart } from "../Chart";

const OVER = "#d4380d";
const NORMAL = "#4e79a7";

/** Token-length histogram; bins at or beyond the context length are drawn in red. */
export function LengthHistogram({ report, height = 260 }: { report: LengthReport; height?: number }) {
  const { t } = useTranslation();
  const h = report.histogram;
  if (!h || !h.counts.length) return null;
  const context = report.context.length;
  const labels = h.counts.map((_, i) => `${h.edges[i].toLocaleString()}–${(h.edges[i + 1] - 1).toLocaleString()}`);
  const data = h.counts.map((c, i) => ({
    value: c,
    itemStyle: { color: context && h.edges[i + 1] - 1 > context ? OVER : NORMAL },
  }));
  return (
    <Chart
      ariaLabel={t("preview:lengths.histogram")}
      height={height}
      option={{
        grid: { left: 48, right: 16, top: 16, bottom: 56 },
        tooltip: { trigger: "axis" },
        xAxis: {
          type: "category",
          data: labels,
          name: t("preview:lengths.tokensAxis"),
          nameLocation: "middle",
          nameGap: 40,
          axisLabel: { hideOverlap: true },
        },
        yAxis: { type: "value", name: t("preview:lengths.countAxis"), minInterval: 1 },
        series: [{ type: "bar", name: t("preview:lengths.countAxis"), data, barCategoryGap: "8%" }],
      }}
    />
  );
}
