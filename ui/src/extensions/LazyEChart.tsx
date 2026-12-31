import { lazy, Suspense, type ComponentProps } from "react";
import { useTranslation } from "react-i18next";
import type EChart from "../components/EChart";

type Props = ComponentProps<typeof EChart>;

function Unavailable({ height }: Props) {
  const { t } = useTranslation("analytics");
  return <div style={{ height, display: "flex", alignItems: "center", justifyContent: "center" }}>{t("chart.unavailable")}</div>;
}

export function lazyEChart(load: () => Promise<{ default: typeof EChart }> = () => import("../components/EChart")) {
  // Only a failed import becomes a placeholder; render errors still reach the page's boundary.
  const Chart = lazy(() => load().catch(() => ({ default: Unavailable })));
  return function LazyEChart(props: Props) {
    return <Suspense fallback={<div style={{ height: props.height }} />}><Chart {...props} /></Suspense>;
  };
}

export default lazyEChart();
