import { Segmented, Space, Typography } from "antd";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { CompareResponse } from "../../api/types";
import { Chart } from "../../components/Chart";
import { colors } from "../../theme";

type Mode = "bar" | "radar";
export const MIN_RADAR_AXES = 3;

/** Chart value: percent scores are plotted 0–100, other kinds as-is. */
const plot = (score: number | null, kind: string) => (score == null ? null : kind === "percent" ? score * 100 : score);

/** Task labels, disambiguated with the id tail when two tasks share name and model. */
export function taskLabels(tasks: CompareResponse["tasks"]): string[] {
  const base = tasks.map((tk) => `${tk.name} · ${tk.model_label}`);
  return base.map((b, i) => (base.filter((x) => x === b).length > 1 ? `${b} (${tasks[i].task_id.slice(-4)})` : b));
}

export function CompareChart({ data }: { data: CompareResponse }) {
  const { t } = useTranslation();
  const [mode, setMode] = useState<Mode>("bar");
  const rows = useMemo(() => data.rows.filter((r) => r.cells.some((c) => c.score != null)), [data.rows]);
  const radarOk = rows.length >= MIN_RADAR_AXES;
  const active: Mode = mode === "radar" && !radarOk ? "bar" : mode;
  const labels = useMemo(() => taskLabels(data.tasks), [data.tasks]);

  const option = useMemo(() => {
    const valueOf = (taskId: string, r: (typeof rows)[number]) =>
      plot(r.cells.find((c) => c.task_id === taskId)?.score ?? null, r.display_kind);
    const allPercent = rows.every((r) => r.display_kind === "percent");
    if (active === "bar")
      return {
        color: [...colors.chart],
        tooltip: { trigger: "axis", axisPointer: { type: "shadow" } },
        legend: { type: "scroll", top: 0 },
        grid: { left: 8, right: 16, top: 40, bottom: 8, containLabel: true },
        xAxis: { type: "category", data: rows.map((r) => r.pretty_name), axisLabel: { interval: 0 } },
        yAxis: { type: "value", min: 0, ...(allPercent ? { max: 100 } : {}) },
        series: data.tasks.map((tk, i) => ({
          name: labels[i],
          type: "bar",
          data: rows.map((r) => valueOf(tk.task_id, r)),
        })),
      };
    return {
      color: [...colors.chart],
      tooltip: {},
      legend: { type: "scroll", top: 0 },
      radar: {
        radius: "62%",
        center: ["50%", "56%"],
        indicator: rows.map((r) => ({
          name: r.pretty_name,
          max: r.display_kind === "percent" ? 100 : Math.max(1, ...r.cells.map((c) => c.score ?? 0)) * 1.1,
        })),
      },
      series: data.tasks.map((tk, i) => ({
        name: labels[i],
        type: "radar",
        areaStyle: { opacity: 0.08 },
        data: [{ name: labels[i], value: rows.map((r) => valueOf(tk.task_id, r) ?? 0) }],
      })),
    };
  }, [active, rows, data.tasks, labels]);

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Space wrap>
        <Segmented<Mode>
          aria-label={t("compare:chart.mode")}
          value={active}
          onChange={setMode}
          options={[
            { value: "bar", label: t("compare:chart.bar") },
            { value: "radar", label: t("compare:chart.radar"), disabled: !radarOk },
          ]}
        />
        {!radarOk ? (
          <Typography.Text type="secondary">{t("compare:chart.radarNeeds", { count: MIN_RADAR_AXES })}</Typography.Text>
        ) : null}
      </Space>
      <Chart option={option} ariaLabel={t(`compare:chart.label.${active}`)} height={340} />
    </Space>
  );
}
