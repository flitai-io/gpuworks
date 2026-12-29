import { HelpTip } from "../../ui-kit/HelpTip";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

// Metrics that carry a one-line definition. The wording lives in the
// evaluations locale under metricHelp.<key>.
export type MetricHelpKey = "pareto" | "output" | "total" | "request" | "interactivity" | "ttft" | "tpot" | "latency" | "maxOutput" | "maxTotal" | "success" | "requestRate" | "concurrency";

// MetricLabel renders a metric name followed by a help icon whose tooltip
// gives the metric's definition.
export default function MetricLabel({ label, help }: { label: ReactNode; help: MetricHelpKey }) {
	const { t } = useTranslation("evaluations");
	const definition = t(`metricHelp.${help}`);
	return <span className="inline-flex items-center gap-1 whitespace-nowrap">
		<span>{label}</span>
		<HelpTip label={definition} content={definition} />
	</span>;
}
