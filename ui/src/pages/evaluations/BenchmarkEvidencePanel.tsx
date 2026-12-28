import { Button } from "../../components/ui/button";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { Notice } from "../../ui-kit/Notice";
import { FramedTable } from "../../ui-kit/FramedTable";
import { Facts } from "../../ui-kit/Facts";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Pager } from "../../ui-kit/Pager";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { BenchmarkPoint, BenchmarkRun, BenchmarkTokenDistribution } from "../../api";

const number = (value: number) => value.toLocaleString(undefined, { maximumFractionDigits: 2 });
const ratio = (numerator: number, denominator: number, unknown: string) => denominator > 0 ? `${number(numerator / denominator * 100)}%` : unknown;
const mean = (value: BenchmarkTokenDistribution, unknown: string) => value.count > 0 ? number(value.total / value.count) : unknown;

// loadedTokenizer words the tokenizer the executor says it loaded: the
// server's two fixed values, otherwise the reference itself. Evidence that
// did not record it is unknown, never the configured reference.
const loadedTokenizer = (loaded: string | undefined, t: (key: string) => string, unknown: string) =>
  !loaded ? unknown : loaded === "engine" ? t("evidence.tokenizerEngine") : loaded === "none" ? t("evidence.tokenizerNone") : loaded;

// Collapsed until the reader opens it; a report capture passes expanded so the
// exported page keeps the section.
export default function BenchmarkEvidencePanel({ run, point, expanded = false }: { run: BenchmarkRun; point?: BenchmarkPoint; expanded?: boolean }) {
  const { t } = useTranslation("evaluations");
  // Mount on first expansion and keep nested disclosures alive when closed.
  const [open, setOpen] = useState<boolean>();
  return <Accordion type="single" collapsible value={expanded || open ? "evidence" : ""} onValueChange={(next: string) => setOpen(next === "evidence")}>
    <AccordionItem value="evidence">
      <div className="flex items-center justify-between gap-2">
        <div className="min-w-0 flex-1"><AccordionTrigger>{t("evidence.title")}</AccordionTrigger></div>
        {point?.detail_path && <Button asChild size="sm" variant="secondary">
          <a data-report-exclude href={`/api/v1/benchmarks/${run.id}/points/${point.seq}/detail`}>{t("evidence.download")}</a>
        </Button>}
      </div>
      <AccordionContent>{(open !== undefined || expanded) && <EvidenceBody point={point} expanded={expanded} />}</AccordionContent>
    </AccordionItem>
  </Accordion>;
}

function EvidenceBody({ point, expanded }: { point?: BenchmarkPoint; expanded: boolean }) {
  const { t } = useTranslation("evaluations");
  const [page, setPage] = useState(1);
  const evidence = point?.long_tail?.evidence;
  const unknown = t("evidence.unknown");
  if (!evidence || evidence.version !== 1) return <Notice role="alert" tone="info" title={t("evidence.missing")} />;
  const { plan, outcomes, all, timing, execution } = evidence;
  const groups = [
    { key: "all", name: t("evidence.all"), value: all },
    { key: "first", name: t("evidence.first"), value: evidence.first_turn },
    { key: "followup", name: t("evidence.followup"), value: evidence.followup_turns },
  ];
  const duration = timing.started_at && timing.finished_at ? (Date.parse(timing.finished_at) - Date.parse(timing.started_at)) / 1000 : undefined;
  const outputPolicy = plan.output_policy === "natural" ? t("evidence.natural") : plan.output_policy === "ignore_eos_requested" ? t("evidence.ignoreEOSRequested") : unknown;
  const counts = [
    ["planned", plan.planned_requests], ["attempted", all.attempted], ["success", all.success], ["failed", all.failed],
    ["canceled", all.canceled], ["skipped", outcomes.skipped], ["beforeStart", outcomes.canceled_before_start], ["retry", outcomes.retry_count],
  ] as const;
  const tokenRows = [
    { key: "input", name: t("evidence.input"), effective: all.tokens.input, server: all.tokens.server_input, local: all.tokens.local_input },
    { key: "output", name: t("evidence.output"), effective: all.tokens.output, server: all.tokens.server_output, local: all.tokens.local_output },
  ];
  const metricColumns = (field: "ttft" | "tpot" | "last_output_latency" | "completion", title: string) => ({
    title, key: field, render: (_: unknown, row: typeof groups[number]) => {
      const summary = row.value[field];
      return summary.count > 0 ? `${number(summary.p50_ms)} / ${number(summary.p99_ms)} ms · n=${summary.count}` : unknown;
    },
  });
  // TTFT counts reasoning; first visible answer text is a separate time, and a
  // reasoning model can finish a request without any.
  const firstContentColumn = {
    title: t("evidence.firstContent"), key: "first_content", render: (_: unknown, row: typeof groups[number]) => {
      const summary = row.value.first_content;
      const timing = summary && summary.count > 0 ? `${number(summary.p50_ms)} / ${number(summary.p99_ms)} ms · n=${summary.count}` : unknown;
      return row.value.no_content ? `${timing} · ${t("evidence.noContent", { count: row.value.no_content })}` : timing;
    },
  };
  const timings = [metricColumns("ttft", "TTFT"), firstContentColumn, metricColumns("tpot", "TPOT"),
    metricColumns("last_output_latency", t("evidence.lastOutput")), metricColumns("completion", t("evidence.completion"))];
  const reasonRows = Object.entries(all.finish_reasons || {}).map(([reason, count]) => ({ reason, count }));
  const finishUnknown = Math.max(0, all.attempted - reasonRows.reduce((total, row) => total + row.count, 0));
  const sessions = evidence.sessions || [];
  const pageCount = Math.ceil(sessions.length / 10);
  const current = Math.min(page, Math.max(1, pageCount));
  const firstPage = Math.max(1, Math.min(current - 2, pageCount - 4));
  return <div className="flex min-w-0 flex-col gap-4">
      <Facts columns={4} items={[
        ...counts.map(([key, value]) => ({ key, label: t(`evidence.${key}`), value: number(value) })),
        { key: "requestRate", label: t("evidence.requestSuccess"), value: ratio(all.success, all.attempted, unknown) },
        { key: "sessions", label: t("evidence.completedSessions"), value: `${outcomes.completed_sessions} / ${plan.planned_sessions}` },
        { key: "sessionRate", label: t("evidence.sessionCompletion"), value: ratio(outcomes.completed_sessions, plan.planned_sessions, unknown) },
        { key: "duration", label: t("evidence.duration"), value: duration != null && duration >= 0 ? `${number(duration)} s` : unknown },
        { key: "sessionSpeed", label: t("evidence.sessionsPerMinute"), value: duration && duration > 0 ? number(outcomes.completed_sessions * 60 / duration) : unknown },
        { key: "sessionTime", label: t("evidence.sessionLatency"), value: timing.completed_session_latency.count > 0 ? `${number(timing.completed_session_latency.p50_ms)} / ${number(timing.completed_session_latency.p99_ms)} ms · n=${timing.completed_session_latency.count}` : unknown },
      ]} />
      {expanded && <p>{t("evidence.percentiles")}</p>}
      <FramedTable style={{ minWidth: 900 }}>
        <TableHeader><TableRow>
          <TableHead>{t("evidence.group")} {!expanded && <HelpTip content={t("evidence.percentiles")} />}</TableHead>
          <TableHead>{t("evidence.attempted")}</TableHead>
          {timings.map(col => <TableHead key={col.key}>{col.title}</TableHead>)}</TableRow></TableHeader>
        <TableBody>{groups.map(row => <TableRow key={row.key}>
          <TableCell>{row.name}</TableCell>
          <TableCell>{row.value.attempted}</TableCell>
          {timings.map(col => <TableCell key={col.key}>{col.render(undefined, row)}</TableCell>)}</TableRow>)}</TableBody>
      </FramedTable>
      <h3 className="font-semibold">{t("evidence.tokens")} {!expanded && <HelpTip content={t("evidence.localEstimate")} />}</h3>
      <Facts framed={false} columns={2} items={[
        { key: "budget", label: t("evidence.outputBudget"), value: plan.output_budget || unknown },
        { key: "policy", label: t("evidence.outputPolicy"), value: outputPolicy },
        { key: "context", label: t("evidence.contextPeak"), value: all.tokens.context.count > 0 ? number(all.tokens.context.max) : unknown },
        { key: "failedOutput", label: t("evidence.failedOutput"), value: all.tokens.failed_output.count > 0 ? number(all.tokens.failed_output.total) : unknown },
      ]} />
      <FramedTable style={{ minWidth: 620 }}>
        <TableHeader><TableRow>
          <TableHead>{t("evidence.tokenType")}</TableHead>
          <TableHead>{t("evidence.observedMean")}</TableHead>
          <TableHead>{t("evidence.serverMean")}</TableHead>
          <TableHead>{t("evidence.localMean")}</TableHead>
          <TableHead>{t("evidence.peak")}</TableHead>
          <TableHead>{"P50 / P99"}</TableHead></TableRow></TableHeader>
        <TableBody>{tokenRows.map(row => <TableRow key={row.key}>
          <TableCell>{row.name}</TableCell>
          <TableCell>{mean(row.effective, unknown)}</TableCell>
          <TableCell>{mean(row.server, unknown)}</TableCell>
          <TableCell>{mean(row.local, unknown)}</TableCell>
          <TableCell>{row.effective.count > 0 ? number(row.effective.max) : unknown}</TableCell>
          <TableCell>{row.effective.count > 0 ? `${number(row.effective.p50)} / ${number(row.effective.p99)}` : unknown}</TableCell></TableRow>)}</TableBody>
      </FramedTable>
      {expanded && <p>{t("evidence.localEstimate")}</p>}
      <h3 className="font-semibold">{t("evidence.cache")}</h3>
      <FramedTable>
        <TableHeader><TableRow>
          <TableHead>{t("evidence.group")}</TableHead>
          <TableHead>{t("evidence.cacheReported")}</TableHead>
          <TableHead>{t("evidence.cacheUnknown")}</TableHead>
          <TableHead>{t("evidence.coverage")}</TableHead>
          <TableHead>{t("evidence.cacheWeighted")}</TableHead></TableRow></TableHeader>
        <TableBody>{groups.map(row => <TableRow key={row.key}>
          <TableCell>{row.name}</TableCell>
          <TableCell>{`${row.value.cache.reported} / ${row.value.attempted}`}</TableCell>
          <TableCell>{row.value.cache.unknown}</TableCell>
          <TableCell>{ratio(row.value.cache.reported, row.value.attempted, unknown)}</TableCell>
          <TableCell>{ratio(row.value.cache.cached_tokens, row.value.cache.input_tokens, unknown)}</TableCell></TableRow>)}</TableBody>
      </FramedTable>
      <Notice role="alert" tone="info" title={t("evidence.cacheState", { policy: execution.cache_policy === "unknown" ? unknown : execution.cache_policy, state: execution.cache_state === "unknown" ? unknown : execution.cache_state })} children={t("evidence.cacheIndependent")} />
      <Facts framed={false} columns={2} items={[
        { key: "finish", label: t("evidence.finishReason"), value: `${reasonRows.map(({ reason, count }) => `${reason}: ${count}`).join(" · ")}${reasonRows.length ? " · " : ""}${unknown}: ${finishUnknown}` },
        { key: "errors", label: t("evidence.errorStages"), value: Object.entries(all.error_stages || {}).map(([stage, count]) => `${stage}: ${count}`).join(" · ") || unknown },
        { key: "seed", label: t("evidence.seed"), value: String(execution.seed) },
        { key: "warmup", label: t("evidence.warmup"), value: `${execution.warmup_succeeded} / ${execution.warmup_requests}` },
        { key: "tokenizerConfigured", label: t("evidence.tokenizerConfigured"), value: execution.tokenizer_source || t("evidence.tokenizerNone") },
        { key: "tokenizerLoaded", label: t("evidence.tokenizerLoaded"), value: loadedTokenizer(execution.tokenizer_loaded, t, unknown) },
      ]} />
      <Accordion type="single" collapsible><AccordionItem value="sessions">
        <AccordionTrigger>{t("evidence.sessions")}</AccordionTrigger>
        <AccordionContent>
        {evidence.sessions_truncated && <Notice role="alert" tone="warning" title={t("evidence.sessionTruncated")} />}
        <FramedTable style={{ minWidth: 620 }}>
        <TableHeader><TableRow>
          <TableHead>{t("evidence.session")}</TableHead>
          <TableHead>{t("evidence.sessionState")}</TableHead>
          <TableHead>{t("evidence.rounds")}</TableHead>
          <TableHead>{t("evidence.skipped")}</TableHead>
          <TableHead>{t("evidence.sent")}</TableHead>
          <TableHead>{t("evidence.finished")}</TableHead></TableRow></TableHeader>
        <TableBody>{!sessions.length && <TableRow><TableCell colSpan={6} className="text-center">{t("common:dataTable.empty")}</TableCell></TableRow>}{sessions.slice((current - 1) * 10, current * 10).map(row => <TableRow key={row.session_id}>
          <TableCell>{row.session_id}</TableCell>
          <TableCell>{t(`evidence.state.${row.state}`, { defaultValue: row.state })}</TableCell>
          <TableCell>{`${row.success} / ${row.planned_turns}`}</TableCell>
          <TableCell>{row.skipped}</TableCell>
          <TableCell>{row.started_at || unknown}</TableCell>
          <TableCell>{row.finished_at || unknown}</TableCell></TableRow>)}</TableBody>
      </FramedTable>
        {pageCount > 1 && <div data-report-exclude className="flex flex-wrap items-center justify-end gap-1">
          {Array.from({ length: Math.min(5, pageCount) }, (_, i) => firstPage + i).map(n =>
            <Button key={n} type="button" size="sm" variant={n === current ? "secondary" : "ghost"}
              aria-current={n === current ? "page" : undefined} onClick={() => setPage(n)}>{n}</Button>)}
          <Pager page={current} pageSize={10} total={sessions.length} onChange={setPage} />
        </div>}
        <span className="text-fg-muted">{t("evidence.timelineExport")}</span>
      </AccordionContent></AccordionItem></Accordion>
    </div>;
}
