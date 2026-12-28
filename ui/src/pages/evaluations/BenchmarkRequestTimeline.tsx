import { Card } from "../../components/ui/card";
import { Button } from "../../components/ui/button";
import EmptyState from "../../components/EmptyState";
import { Pager } from "../../ui-kit/Pager";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { Facts } from "../../ui-kit/Facts";
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { colors as themeColors } from '../../theme/tokens';
import type { BenchmarkRequestTimeline as Timeline, BenchmarkTimelineRecord } from '../../api';

interface Props {
  data?: Timeline;
  loading: boolean;
  error?: Error | null;
  onRetry: () => void;
  // The point's measured attempts (its evidence); unknown for older records.
  attempted?: number;
  // The run recorded BENCHMARK_DETAIL_PARTS_MISSING.
  partsMissing?: boolean;
}

const colors = { wait: themeColors.chartPrimary, generate: themeColors.success, finish: themeColors.muted, content: themeColors.chartTeal, failure: themeColors.danger };
const pageSize = 25;
function time(value: string | null | undefined): number | null {
  if (!value) return null;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : null;
}
function events(record: BenchmarkTimelineRecord) {
  return [record.metrics.started_at, record.metrics.first_output_at, record.metrics.first_content_at,
    record.metrics.last_output_at, record.metrics.finished_at].map(time);
}

export default function BenchmarkRequestTimeline({ data, loading, error, onRetry, attempted, partsMissing }: Props) {
  const { t } = useTranslation('evaluations');
  const [page, setPage] = useState(1);
  const [selected, setSelected] = useState<BenchmarkTimelineRecord>();
  const records = data?.records ?? [];
  const pageCount = Math.ceil(records.length / pageSize);
  const currentPage = Math.min(page, Math.max(1, pageCount));
  const firstPage = Math.max(1, Math.min(currentPage - 2, pageCount - 4));
  const changePage = (next: number) => { setPage(next); setSelected(undefined); };
  const visible = records.slice((currentPage - 1) * pageSize, currentPage * pageSize);
  const known = records.flatMap(events).filter((value): value is number => value !== null);
  const start = known.length ? Math.min(...known) : 0;
  const end = known.length ? Math.max(...known) : start;
  const width = 1000, left = 230, right = 975, rowHeight = 34;
  const x = (value: number) => left + (value - start) / (end - start || 1) * (right - left);
  const unknown = t('timeline.unknown');
  // The records this read returned (bounded by the timeline's read limit),
  // against the requests the point attempted.
  const shownOf = t('timeline.shownOf', { shown: records.length, attempted: attempted ?? unknown });
  const identity = (record: BenchmarkTimelineRecord) => `${t('timeline.session')} ${record.session_id || unknown} · ${t('timeline.turn')} ${record.turn ?? unknown} · ${t('timeline.attempt')} ${record.attempt ?? unknown}`;
  const value = (input: string | number | null | undefined) => input === null || input === undefined || input === '' || (typeof input === 'number' && !Number.isFinite(input)) ? unknown : typeof input === 'number' ? input.toLocaleString(undefined, { maximumFractionDigits: 3 }) : input;
  const timestamp = (input: string | null) => time(input) === null ? unknown : input;
  // No request is selected until the reader picks one.
  const active = selected && visible.includes(selected) ? selected : undefined;
  const details = active ? [
    { key: 'session', label: t('timeline.session'), value: value(active.session_id) },
    { key: 'turn', label: t('timeline.turn'), value: value(active.turn) },
    { key: 'attempt', label: t('timeline.attempt'), value: value(active.attempt) },
    { key: 'plannedTurns', label: t('timeline.plannedTurns'), value: value(active.planned_turns) },
    { key: 'outputBudget', label: t('timeline.outputBudget'), value: value(active.output_budget) },
    { key: 'sent', label: t('timeline.sent'), value: timestamp(active.metrics.started_at) },
    { key: 'firstOutput', label: t('timeline.firstOutput'), value: timestamp(active.metrics.first_output_at) },
    { key: 'firstContent', label: t('timeline.firstContent'), value: timestamp(active.metrics.first_content_at) },
    { key: 'lastOutput', label: t('timeline.lastOutput'), value: timestamp(active.metrics.last_output_at) },
    { key: 'finished', label: t('timeline.finished'), value: timestamp(active.metrics.finished_at) },
    { key: 'ttft', label: t('timeline.ttft'), value: value(active.metrics.ttft_ms) },
    { key: 'tpot', label: t('timeline.tpot'), value: value(active.metrics.tpot_ms) },
    { key: 'completion', label: t('timeline.completion'), value: value(active.metrics.completion_ms) },
    { key: 'latency', label: t('timeline.latency'), value: value(active.metrics.latency_ms) },
    { key: 'httpStatus', label: t('timeline.httpStatus'), value: value(active.http_status) },
    { key: 'errorStage', label: t('timeline.errorStage'), value: value(active.error_stage) },
    { key: 'errorText', label: t('timeline.errorText'), value: value(active.error_text) },
    { key: 'finishReason', label: t('timeline.finishReason'), value: value(active.finish_reason) },
    { key: 'inputTokens', label: t('timeline.inputTokens'), value: active.input_source ? value(active.metrics.input_tokens) : unknown },
    { key: 'outputTokens', label: t('timeline.outputTokens'), value: active.output_source ? value(active.metrics.output_tokens) : unknown },
    { key: 'inputSource', label: `${t('timeline.inputTokens')} · ${t('timeline.source')}`, value: active.input_source ? t(`evidence.source.${active.input_source}`, { defaultValue: active.input_source }) : unknown },
    { key: 'outputSource', label: `${t('timeline.outputTokens')} · ${t('timeline.source')}`, value: active.output_source ? t(`evidence.source.${active.output_source}`, { defaultValue: active.output_source }) : unknown },
  ] : [];

  return <Card className="benchmark-request-timeline min-w-0 p-4">
    <h3 className="mb-4 font-semibold">{t('timeline.title')}</h3>
    {loading ? <div className="min-h-20" aria-label={t('timeline.loading')}><Spinner label={t('timeline.loading')} /></div>
      : error ? <Notice role="alert" tone="danger" title={t('timeline.loadFailed')} children={error.message} action={<Button data-report-exclude onClick={onRetry}>{t('timeline.retry')}</Button>} />
        // Incomplete detail cannot arrive any more, so it offers no retry.
        : !data || data.status === 'disabled' || data.status === 'unavailable' || data.status === 'incomplete' ? <Notice role="alert" tone={data?.status === 'incomplete' ? 'warning' : 'info'} title={t(data?.status === 'disabled' ? 'timeline.disabled' : data?.status === 'incomplete' ? 'timeline.incomplete' : 'timeline.unavailable')}
          children={data?.status === 'incomplete' ? [t(partsMissing ? 'timeline.incompletePartsMissing' : 'timeline.incompleteUnknown'), shownOf, t('timeline.rerunHint')].join(' ') : undefined}
          action={data?.status !== 'disabled' && data?.status !== 'incomplete' ? <Button data-report-exclude onClick={onRetry}>{t('timeline.retry')}</Button> : undefined} />
          : <div className="flex min-w-0 flex-col gap-4">
            {data.status === 'truncated' && <Notice role="alert" tone="warning" title={t('timeline.truncated')} children={shownOf} />}
            {records.length === 0 ? <EmptyState description={t('timeline.empty')} /> : <>
              <span>{t('timeline.scope', { start: (currentPage - 1) * pageSize + 1, end: Math.min(currentPage * pageSize, records.length), total: records.length })}</span>
              <div className="flex flex-wrap gap-2">{(['wait', 'generate', 'finish', 'content', 'failure'] as const).map((kind) => <span key={kind} style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}><span style={{ width: 12, height: 12, background: colors[kind], display: 'inline-block' }} />{t(`timeline.${{ wait: 'legendWait', generate: 'legendGenerate', finish: 'legendFinish', content: 'legendContent', failure: 'legendFailure' }[kind]}`)}</span>)}</div>
              <span data-report-exclude className="text-fg-muted">{t('timeline.selectHint')}</span>
              <div style={{ overflowX: 'auto' }}>
                <svg role="group" aria-label={t('timeline.title')} viewBox={`0 0 ${width} ${visible.length * rowHeight + 50}`} style={{ width: '100%', minWidth: 700, display: 'block' }}>
                  {known.length > 0 && [0, 0.25, 0.5, 0.75, 1].map((fraction) => <g key={fraction}>
                    <line x1={left + fraction * (right - left)} x2={left + fraction * (right - left)} y1={25} y2={visible.length * rowHeight + 25} stroke={themeColors.border} />
                    <text x={left + fraction * (right - left)} y={16} textAnchor="middle" fontSize={11} fill="currentColor">{((end - start) * fraction / 1000).toFixed(2)} {t('timeline.seconds')}</text>
                  </g>)}
                  {visible.map((record, index) => {
                    const [sent, firstOutput, firstContent, lastOutput, finished] = events(record);
                    const y = 40 + index * rowHeight;
                    const failure = Boolean(record.error_text || record.error_stage || record.canceled || (record.http_status && record.http_status >= 400));
                    const segments = firstOutput === null && failure ? [[sent, finished, 'failure']] as const : [[sent, firstOutput, 'wait'], [firstOutput, lastOutput, 'generate'], [lastOutput, finished, 'finish']] as const;
                    const hasBar = segments.some(([from, to]) => from !== null && to !== null && to >= from);
                    return <g key={(currentPage - 1) * pageSize + index} role="button" tabIndex={0} aria-label={identity(record)} aria-pressed={active === record} onClick={() => setSelected(record)} onKeyDown={(event) => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); setSelected(record); } }} style={{ cursor: 'pointer', outlineOffset: 2 }}>
                      <title>{identity(record)}</title>
                      <rect x={0} y={y - 14} width={width} height={rowHeight - 2} fill={active === record ? themeColors.primarySoft : 'transparent'} />
                      <text x={5} y={y + 4} fontSize={11} fill="currentColor">{identity(record).slice(0, 42)}</text>
                      {segments.map(([from, to, kind]) => from !== null && to !== null && to >= from ? <rect key={kind} data-phase={kind} x={x(from)} y={y - 7} width={Math.max(1, x(to) - x(from))} height={14} rx={2} fill={colors[kind]} /> : null)}
                      {firstContent !== null && <line data-phase="content" x1={x(firstContent)} x2={x(firstContent)} y1={y - 11} y2={y + 11} stroke={colors.content} strokeWidth={3} />}
                      {!hasBar && <text x={left + 5} y={y + 4} fontSize={11} fill="currentColor">{t('timeline.noTiming')}</text>}
                    </g>;
                  })}
                </svg>
              </div>
              <div data-report-exclude className="flex flex-wrap items-center justify-end gap-1">
                {pageCount > 1 && Array.from({ length: Math.min(5, pageCount) }, (_, i) => firstPage + i).map(n =>
                  <Button key={n} type="button" size="sm" variant={n === currentPage ? "secondary" : "ghost"}
                    aria-current={n === currentPage ? "page" : undefined} onClick={() => changePage(n)}>{n}</Button>)}
                <Pager page={currentPage} total={records.length} pageSize={pageSize} onChange={changePage} />
              </div>
              {active && <Facts title={t('timeline.requestDetails')} columns={3} items={details} />}
            </>}
          </div>}
  </Card>;
}
