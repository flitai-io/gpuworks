import { Card } from "../../components/ui/card";
import { Button } from "../../components/ui/button";
import { Badge, type BadgeColor, type BadgeStatus } from "../../components/ui/badge";
import EmptyState from "../../components/EmptyState";
import { Notice } from "../../ui-kit/Notice";
import type { BenchmarkMeta, BenchmarkPoint, BenchmarkRun } from "../../api";
import { useTranslation } from "react-i18next";
import { bestPoint, format, pointMeetsSLA, pointParameterLabel, pointTokenRate, verdictPresentation } from "./evaluationUtils";
import { localizedText } from "../../i18n/localizedText";
import MetricLabel from "./MetricLabel";
import BenchmarkLifecycle from "./BenchmarkLifecycle";

export default function VerdictCard({ run, meta, onRerun }: { run: BenchmarkRun; meta?: BenchmarkMeta; onRerun?: (maxConcurrency?: number) => void }) {
	const { t, i18n } = useTranslation("evaluations");
	const language = i18n.resolvedLanguage || i18n.language;
	const presentation = verdictPresentation(run, t);
	const point = (run.points?.length ? bestPoint(run) : undefined) as BenchmarkPoint | undefined;
	const status = meta?.statuses.find((item) => item.value === run.state);
	const successRate = point ? point.success / Math.max(1, point.success + point.errors) * 100 : undefined;
	// An ended run has a verdict; an open one only a best point so far.
	const terminal = run.ended;
	const nearest = !terminal && run.mode === "sla" && point && !pointMeetsSLA(run, point);
	const cardTitle = terminal ? t("verdictCard.verdict") : nearest ? t("verdictCard.nearest") : t("verdictCard.best");
	return (
		<Card className="benchmark-verdict-card min-w-0 p-4">
			<h3 className="mb-3 flex items-center gap-2 font-semibold">{cardTitle}
				<Badge {...statusBadgeProps(status?.color)}>{localizedText(status?.label, language) || run.state}</Badge>
			</h3>
			<Notice role="alert"
				tone={presentation.tone === "error" ? "danger" : presentation.tone}
				title={presentation.title}
				children={presentation.description}
				action={presentation.suggestion && onRerun ? <Button data-report-exclude onClick={() => onRerun(presentation.suggestion?.maxConcurrency)}>{presentation.suggestion.label}</Button> : undefined}
			/>
			{point ? <span className="text-fg-muted" style={{ display: "block", marginTop: 12 }}>{cardTitle} · {pointParameterLabel(point)}</span> : <EmptyState compact description={t("verdictCard.waiting")} />}
			<div className="mt-4 grid gap-3 min-[576px]:grid-cols-4">
				<div><div className="text-fg-muted"><MetricLabel label={t("verdictCard.output")} help="output" /></div><span className="text-heading tabular-nums">{format(point ? pointTokenRate(point, "output_tput") : undefined)}</span> tok/s</div>
				<div><div className="text-fg-muted"><MetricLabel label={t("verdictCard.total")} help="total" /></div><span className="text-heading tabular-nums">{format(point ? pointTokenRate(point, "total_tput") : undefined)}</span> tok/s</div>
				<div><div className="text-fg-muted"><MetricLabel label={t("verdictCard.request")} help="request" /></div><span className="text-heading tabular-nums">{format(point?.request_tput)}</span> req/s</div>
				<div><div className="text-fg-muted"><MetricLabel label={t("verdictCard.success")} help="success" /></div><span className="text-heading tabular-nums">{format(successRate)}</span> %</div>
			</div>
			<BenchmarkLifecycle run={run} />
		</Card>
	);
}

function statusBadgeProps(color?: string): { status?: BadgeStatus; color?: BadgeColor } {
	switch (color) {
		case "green": case "success": return { status: "success" };
		case "red": case "error": return { status: "danger" };
		case "blue": case "processing": return { status: "info" };
		case "gold": case "orange": case "warning": return { status: "warning" };
		case "purple": return { color: "purple" };
		default: return { status: "neutral" };
	}
}
