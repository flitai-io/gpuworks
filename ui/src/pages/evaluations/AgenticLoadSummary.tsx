import { FormField } from "../../ui-kit/form/FormField";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { HelpTip } from "../../ui-kit/HelpTip";
import { useTranslation } from "react-i18next";
import type { BenchmarkMeta } from "../../api";
import { formatAgenticTokens, summarizeAgenticLoad } from "./agenticWorkload";

export default function AgenticLoadSummary({ summary, meta, onPresetChange }: { summary: ReturnType<typeof summarizeAgenticLoad>; meta: BenchmarkMeta; onPresetChange: (value: string) => void }) {
	const { t } = useTranslation("evaluations");
	return <>
		<FormField name="agentic_preset" label={t("agentic.meanInput")}>
			{field => <div className="grid grid-cols-[1fr_auto] items-center gap-2">
			<OptionSelect {...field} onChange={next => { field.onChange(next); onPresetChange(next); }} options={meta.agentic_presets.map((preset) => ({
				value: preset.value,
				label: preset.recommended ? `${preset.label} (${t("agentic.recommended")})` : preset.label,
			}))} />
			<HelpTip content={t("agentic.meanInputHelp")} /></div>}
		</FormField>
		<section className="agentic-load-summary agentic-wizard-summary" aria-label={t("agentic.summaryAria")}>
			<div className="grid grid-cols-4 gap-2">
				<Stat label={t("agentic.metric.peakPrompt")} value={formatAgenticTokens(summary.peakPromptTokens)} />
				<Stat label={t("agentic.metric.context")} value={formatAgenticTokens(summary.requiredContextTokens)} />
				<Stat label={t("agentic.metric.turns")} value={String(summary.turns)} />
				<Stat label={t("agentic.result.designReuse")} value={`${(summary.designPrefixReuseRate * 100).toFixed(1)}%`} />
			</div>
			<div className="agentic-summary-foot">
				<span>{t("agentic.turnShape", { input: meta.agentic_defaults.subsequent_turn_input_tokens, output: meta.agentic_defaults.output_tokens })}</span>
				<span>{t("agentic.volume", { sessions: summary.sessions, requests: summary.requests })}</span>
			</div>
		</section>
	</>;
}

function Stat({ label, value }: { label: string; value: string }) {
	return <div className="agentic-summary-stat agentic-wizard-stat"><span className="text-fg-muted">{label}</span><strong>{value}</strong></div>;
}
