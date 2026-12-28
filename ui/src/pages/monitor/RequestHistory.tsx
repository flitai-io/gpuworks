import { useCallback, useEffect, useRef, useState } from "react";
import { Button } from "../../components/ui/button";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { api, type MonitorRange } from "../../api";
import { rangeBounds } from "../../monitorRange";
import type { MemberCoverage } from "../../api/http";
import { MemberCoverageNotice } from "../../components/MemberCoverageNotice";
import { MONITOR_REQUEST_RESULTS, type MonitorRequest, type MonitorRequestResult } from "../../monitorRequestsApi";
import { colors } from "../../theme/tokens";
import { DateTimeRange, type InstantRange } from "../../ui-kit/DateTimeRange";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { NumberInput } from "../../ui-kit/NumberInput";
import RetryNotice from "./RetryNotice";
import { Placeholder, RequestList, type ReplicaLabels } from "./RequestView";

const PAGE_SIZE = 50;

// The filters that pick which finished requests are listed. A change starts
// over at the first page.
interface Filters {
  // An explicit time range; null follows the page's range, ending now.
  window: InstantRange | null;
  results: MonitorRequestResult[];
  // End-to-end bounds in seconds; null and 0 are open.
  minSec: number | null;
  maxSec: number | null;
  // Time-to-first-token bounds in milliseconds; null and 0 are open. Either keeps
  // only streamed replies that had a first token (the server's filter).
  minTtftMs: number | null;
  maxTtftMs: number | null;
}

interface PageState {
  requests: MonitorRequest[];
  // cursors[i] opened page i ("" is the first); the next page's cursor is
  // next. Going back re-reads a page from its cursor.
  cursors: string[];
  next: string;
  // The range the first page applied, pinned so later pages and the total
  // describe the same requests even as "now" moves on.
  fromMS: number;
  toMS: number;
  total: number | null;
  // The members the page's read did not reach.
  coverage: MemberCoverage;
  loading: boolean;
  error: Error | null;
}

// bound is a filter's end as the query takes it, in whole milliseconds:
// nothing and zero both leave it open. The field itself keeps a zero, which is
// also what 0.5 looks like while it is being typed.
const bound = (value: number | null, msPerUnit = 1) => Math.max(0, Math.round((value ?? 0) * msPerUnit)) || undefined;

const EMPTY: PageState = { requests: [], cursors: [""], next: "", fromMS: 0, toMS: 0, total: null, coverage: {}, loading: true, error: null };

// RequestHistory lists a deployment's finished requests a page at a time,
// newest first: within the page's range or a picked one, by result, by
// end-to-end time, and by the caller and replica the view narrows to. Pages
// move by cursor (previous / next), so a page deep in a busy range is as
// quick to read as the first.
export default function RequestHistory({
  deploymentId,
  range,
  apiKey,
  instance,
  replicas,
  onRows,
}: {
  deploymentId: number;
  range: MonitorRange;
  apiKey: number;
  instance: string;
  replicas: ReplicaLabels;
  onRows: (r: MonitorRequest[]) => void;
}) {
  const { t } = useTranslation("monitoring");
  const [filters, setFilters] = useState<Filters>({ window: null, results: [], minSec: null, maxSec: null, minTtftMs: null, maxTtftMs: null });
  const [state, setState] = useState<PageState>(EMPTY);
  // A generation counter drops answers to a query the user has since changed.
  const generation = useRef(0);

  // load reads page index from cursor; the first page (index 0) applies the
  // range afresh, later ones keep the range the first page pinned.
  const load = useCallback(
    async (index: number, cursor: string, pinned: { fromMS: number; toMS: number } | null) => {
      const mine = ++generation.current;
      setState((prev) => ({ ...prev, loading: true, error: null }));
      const window = pinned ?? (filters.window ? { fromMS: filters.window.from, toMS: filters.window.to } : null);
      try {
        const page = await api.monitorRequests(deploymentId, {
          view: "history",
          range,
          ...(window ? { from: window.fromMS, to: window.toMS } : {}),
          limit: PAGE_SIZE,
          key: apiKey,
          instance,
          results: filters.results,
          minMs: bound(filters.minSec, 1000),
          maxMs: bound(filters.maxSec, 1000),
          minTtftMs: bound(filters.minTtftMs),
          maxTtftMs: bound(filters.maxTtftMs),
          cursor,
        });
        if (mine !== generation.current) return;
        onRows(page.requests);
        setState((prev) => ({
          requests: page.requests,
          cursors: [...(index === 0 ? [""] : prev.cursors.slice(0, index)), cursor].slice(0, index + 1),
          next: page.next_cursor,
          fromMS: page.from_ms ?? 0,
          toMS: page.to_ms ?? 0,
          total: index === 0 ? (page.range_total ?? null) : prev.total,
          coverage: { partial: page.partial, unavailable_members: page.unavailable_members },
          loading: false,
          error: null,
        }));
      } catch (e) {
        if (mine !== generation.current) return;
        setState((prev) => ({ ...prev, loading: false, error: e as Error }));
      }
    },
    [deploymentId, range, apiKey, instance, filters, onRows],
  );

  const reload = useCallback(() => void load(0, "", null), [load]);
  useEffect(() => {
    reload();
  }, [reload]);

  const page = state.cursors.length - 1;
  const pinned = { fromMS: state.fromMS, toMS: state.toMS };
  const filtered = filters.results.length > 0 || bound(filters.minSec, 1000) != null || bound(filters.maxSec, 1000) != null || bound(filters.minTtftMs) != null || bound(filters.maxTtftMs) != null || apiKey !== 0 || instance !== "";
  const sampled = state.requests.some((r) => r.weight > 1);

  return (
    <div>
      <div style={{ display: "flex", gap: 8, flexWrap: "wrap", alignItems: "center", marginBottom: 8 }}>
        <DateTimeRange
          size="sm"
          precision="minute"
          label={t("requests.timeRange")}
          value={filters.window}
          startFrom={rangeBounds(range)}
          limits={() => ({ max: dayjs().endOf("day").valueOf() })}
          onChange={(window) => setFilters((f) => ({ ...f, window }))}
          onClear={() => setFilters((f) => ({ ...f, window: null }))}
        />
        <MultiSelect
          size="sm"
          aria-label={t("requests.resultFilter")}
          placeholder={t("requests.allResults")}
          className="w-auto min-w-40"
          value={filters.results}
          onChange={(results) => setFilters((f) => ({ ...f, results: results as MonitorRequestResult[] }))}
          options={MONITOR_REQUEST_RESULTS.map((r) => ({ value: r, label: t(`requests.result.${r}`) }))}
        />
        <div className="flex gap-1">
          <Bound label={t("requests.latencyMin")} unit="s" step={1} value={filters.minSec} onChange={(minSec) => setFilters((f) => ({ ...f, minSec }))} />
          <Bound label={t("requests.latencyMax")} unit="s" step={1} value={filters.maxSec} onChange={(maxSec) => setFilters((f) => ({ ...f, maxSec }))} />
        </div>
        <div className="flex gap-1">
          <Bound label={t("requests.ttftMin")} unit="ms" step={100} precision={0} value={filters.minTtftMs} onChange={(minTtftMs) => setFilters((f) => ({ ...f, minTtftMs }))} />
          <Bound label={t("requests.ttftMax")} unit="ms" step={100} precision={0} value={filters.maxTtftMs} onChange={(maxTtftMs) => setFilters((f) => ({ ...f, maxTtftMs }))} />
        </div>
        <Button size="sm" variant="tertiary" onClick={reload} loading={state.loading && page === 0}>
          {t("requests.reload")}
        </Button>
      </div>
      <MemberCoverageNotice coverages={[state.coverage]} className="monitor-coverage-notice" />
      {state.error && (
        <RetryNotice className="mb-2" title={t("requests.loadFailed")} reason={state.error.message} onRetry={() => void load(page, state.cursors[page], page === 0 ? null : pinned)} />
      )}
      {state.loading && state.requests.length === 0 && !state.error && <Placeholder text={t("requests.loading")} />}
      {!state.loading && !state.error && state.requests.length === 0 && (
        <Placeholder text={filtered ? t("requests.historyEmptyFiltered") : t("requests.historyEmpty")} />
      )}
      {state.requests.length > 0 && <RequestList requests={state.requests} label={t("requests.history")} replicas={replicas} />}
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 8, flexWrap: "wrap", marginTop: 8 }}>
        <span className="text-label text-fg-subtle">
          {state.toMS > 0 &&
            t("requests.rangeSummary", {
              from: dayjs(state.fromMS).format("MM-DD HH:mm"),
              to: dayjs(state.toMS).format("MM-DD HH:mm"),
            })}
          {state.total != null && ` · ${t("requests.rangeTotal", { count: state.total })}`}
          {sampled && <span style={{ color: colors.muted }}> · {t("requests.sampledNote")}</span>}
        </span>
        <div className="flex items-center gap-1.5">
          <Button
            size="sm"
            variant="tertiary"
            disabled={page === 0 || state.loading}
            onClick={() => void load(page - 1, state.cursors[page - 1], page - 1 === 0 ? null : pinned)}
          >
            {t("requests.prevPage")}
          </Button>
          <span className="text-label tabular-nums text-fg-muted">{t("requests.page", { n: page + 1 })}</span>
          <Button size="sm" variant="tertiary" disabled={!state.next || state.loading} onClick={() => void load(page + 1, state.next, pinned)}>
            {t("requests.nextPage")}
          </Button>
        </div>
      </div>
    </div>
  );
}

// Bound is one end of a time filter: a number of its unit. Its name is the placeholder, as the filter
// row has no room for labels.
function Bound({ label, unit, step, precision, value, onChange }: {
  label: string; unit: string; step: number; precision?: number; value: number | null; onChange: (value: number | null) => void;
}) {
  return (
    <NumberInput size="sm" className="w-36" min={0} step={step} precision={precision} unit={unit} aria-label={label} placeholder={label}
      value={value} onChange={onChange} />
  );
}
