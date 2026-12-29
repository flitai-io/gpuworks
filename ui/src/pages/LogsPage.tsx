import { buildQuery, foldTracebacks, HighlightedLine, highlightTokens, levelColor, toCsv } from "./logs/logResults";
export * from "./logs/logResults";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Download01 from "@hugeicons/core-free-icons/Download01Icon";
import { useSearchParams } from "react-router-dom";
import { api, type LogsBucket, type LogEntry, type LogsFilter, type MemberCoverage } from "../api";
import { createHugeIcon } from "../lib/huge-icon";
import { Button } from "../components/ui/button";
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "../components/ui/card";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../components/ui/input-group";
import { Switch } from "../ui-kit/Switch";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { NumberInput } from "../ui-kit/NumberInput";
import { OptionSelect } from "../ui-kit/OptionSelect";
import { Autocomplete } from "@base-ui/react/autocomplete";
import { ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem, ComboboxList } from "../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "../ui-kit/comboboxKeys";
import { logSurfaceStyle } from "../theme/terminalTheme";
import NodePicker from "../nodes/NodePicker";
import PageHeader from "../components/PageHeader";
import { MemberCoverageNotice } from "../components/MemberCoverageNotice";
import { formatTimeSec } from "../i18n/datetime";
import { useTranslation } from "react-i18next";
import LogsHistogram from "./LogsHistogram";
import LogsRangeControl from "./LogsRangeControl";
import { RANGE_MS, histogramBucketMS, initialAbsoluteWindow, type AbsoluteWindow, type RangeKey } from "./logsPageRange";

const DownloadIcon = createHugeIcon(Download01);
// OptionSelect maps "" to no selection, so "all sources" uses a non-empty option value at the UI boundary.
const ALL_SOURCE = "all";

// Quick-search presets, chosen from the error signatures actually present in
// production stores (see artifacts/archive/2026-09-19-log-center/): Python tracebacks,
// the Ascend crash marker, OOM, and container lifecycle failures. Chips
// combine with OR so one click can cover several signatures at once.
const QUICK_CHIPS = ["Traceback", "ERROR", "WARNING", "ERR99999", "out of memory", "no such container"];

const PAGE_SIZE = 500;

function shortId(uuid: string): string {
  return uuid ? uuid.slice(0, 8) : "--------";
}

/** How many instances one search offers; typing narrows the list on the server. */
const INSTANCE_PICKER_PAGE_SIZE = 50;
/** How long typing in the instance filter pauses before the server is searched. */
const INSTANCE_SEARCH_DEBOUNCE_MS = 250;

export default function LogsPage() {
  const { t } = useTranslation("logs");
  const { t: tCommon } = useTranslation("common");
  // Seeds the instance filter and, when both bounds are present, an absolute
  // from/to (e.g. the service monitor page's "→" per-line link,
  // /logs?instance=<uuid>&from=<ms>&to=<ms>) from a deep link - read once on
  // mount, not kept in sync afterwards: this console has no other URL-borne
  // state (node/level/q), so a two-way binding would be more machinery than
  // the one link that needs it. The seeded window is then the range
  // control's custom window, adjustable or replaced like any other choice.
  const [searchParams] = useSearchParams();
  const [absoluteWindow, setAbsoluteWindow] = useState<AbsoluteWindow | null>(() => initialAbsoluteWindow(searchParams));
  const searchInput = useRef<HTMLInputElement>(null);
  const instanceAnchor = useRef<HTMLDivElement>(null);
  const [q, setQ] = useState("");
  const [chips, setChips] = useState<string[]>([]);
  const [instance, setInstance] = useState<string | undefined>(() => searchParams.get("instance") || undefined);
  const [node, setNode] = useState<string | undefined>();
  const [level, setLevel] = useState<string | undefined>();
  const [source, setSource] = useState<string>("instance");
  const [range, setRange] = useState<RangeKey>(() => (absoluteWindow ? "custom" : "24h"));
  const [auto, setAuto] = useState(false);

  const [entries, setEntries] = useState<LogEntry[]>([]);
  const [total, setTotal] = useState<number | undefined>();
  const [capped, setCapped] = useState(false);
  const [histogram, setHistogram] = useState<LogsBucket[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null);

  const [instanceOptions, setInstanceOptions] = useState<{ uuid: string; state: string }[]>([]);
  const [instanceStatus, setInstanceStatus] = useState<"loading" | "ready" | "error">("loading");

  // Context window: anchored on one hit, grep -C style, N is user-adjustable.
  const [context, setContext] = useState<{ anchor: LogEntry; count: number; rows: LogEntry[]; matchIndex: number } | null>(null);
  const [contextN, setContextN] = useState<number | undefined>(5);
  const [contextLoading, setContextLoading] = useState(false);
  const [expandedBlocks, setExpandedBlocks] = useState<Set<string>>(new Set());

  // The next page's cursor, as the server gave it (where the page left each
  // control-plane member); undefined when there is no next page.
  const cursorRef = useRef<string | undefined>(undefined);
  const [hasMore, setHasMore] = useState(false);
  const [coverage, setCoverage] = useState<{ search?: MemberCoverage; histogram?: MemberCoverage }>({});
  const fromRef = useRef<number | undefined>(undefined);

  const effectiveQuery = useMemo(() => buildQuery(q, chips), [q, chips]);
  const tokens = useMemo(() => highlightTokens(effectiveQuery), [effectiveQuery]);

  // Stable per range: a fresh Date.now() every render would change runSearch's
  // identity each render and loop the effect forever. A custom window is
  // fixed by definition (it came from a specific deep link), so it never
  // recomputes off Date.now() the way a preset does.
  const fromMS = useMemo(
    () => (range === "custom" ? absoluteWindow?.from : range === "all" ? undefined : Date.now() - RANGE_MS[range]),
    [range, absoluteWindow],
  );
  const toMS = range === "custom" ? absoluteWindow?.to : undefined;

  const runSearch = useCallback(
    async (append: boolean) => {
      setLoading(true);
      setError(null);
      try {
        const f: LogsFilter = {
          q: effectiveQuery || undefined,
          instance: instance || undefined,
          node: node || undefined,
          level: level || undefined,
          source: source,
          from: append ? fromRef.current : fromMS,
          // The cursor says where the next page starts, not which window it
          // is in: keep the chosen window on every page.
          to: toMS,
          cursor: append ? cursorRef.current : undefined,
          limit: PAGE_SIZE,
          with_total: !append,
        };
        fromRef.current = f.from;
        const page = await api.logsSearch(f);
        setEntries((prev) => (append ? [...prev, ...page.items] : page.items));
        cursorRef.current = page.cursor;
        setHasMore(!!page.cursor);
        setCoverage((prev) => ({ ...prev, search: page }));
        setUpdatedAt(new Date());
        if (!append) {
          setTotal(page.total);
          setCapped(!!page.total_capped);
          api
            .logsHistogram({ q: f.q, instance: f.instance, node: f.node, level: f.level, source: f.source, from: f.from, to: f.to }, histogramBucketMS(range, absoluteWindow))
            .then((list) => {
              setHistogram(list.items);
              setCoverage((prev) => ({ ...prev, histogram: list }));
            })
            .catch(() => setHistogram([]));
        }
      } catch (e) {
        setError(e as Error);
        if (!append) setEntries([]);
      } finally {
        setLoading(false);
      }
    },
    [effectiveQuery, instance, node, level, source, fromMS, toMS, range, absoluteWindow],
  );

  // Instances are searched on the server, one page at a time, once typing
  // pauses. A failed search offers nothing rather than an earlier input's
  // results; the plain text input stays usable either way.
  const [instanceSearch, setInstanceSearch] = useState("");
  useEffect(() => {
    let current = true;
    // Local prefix matches remain available until the server search starts.
    const timer = window.setTimeout(() => {
      setInstanceStatus("loading");
      api.instancesPage({ page: 1, page_size: INSTANCE_PICKER_PAGE_SIZE, q: instanceSearch })
        .then((page) => {
          if (!current) return;
          setInstanceOptions(page.items.map((i) => ({ uuid: i.uuid, state: i.state })));
          setInstanceStatus("ready");
        })
        .catch(() => {
          if (!current) return;
          setInstanceOptions([]);
          setInstanceStatus("error");
        });
    }, INSTANCE_SEARCH_DEBOUNCE_MS);
    return () => { current = false; window.clearTimeout(timer); };
  }, [instanceSearch]);

  useEffect(() => {
    runSearch(false);
  }, [runSearch]);

  // Auto-refresh re-runs the head query, never appending.
  useEffect(() => {
    if (!auto) return;
    const timer = window.setInterval(() => runSearch(false), 5000);
    return () => window.clearInterval(timer);
  }, [auto, runSearch]);

  const exportCsv = () => {
    // A leading BOM lets spreadsheets identify the downloaded text as UTF-8.
    const blob = new Blob(["\uFEFF", toCsv(entries)], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `gpuworks-logs-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, "")}.csv`;
    a.click();
    URL.revokeObjectURL(url);
  };

  // Clicking a histogram bar narrows the window to that bucket. The search's
  // `to` is inclusive, so the window ends 1 ms before the next bucket and
  // holds exactly the rows the bar counted; the narrower window then gets
  // finer buckets, so repeated clicks drill down.
  const pickBucket = (startMS: number) => {
    setAbsoluteWindow({ from: startMS, to: startMS + histogramBucketMS(range, absoluteWindow) - 1 });
    setRange("custom");
  };


  const blocks = useMemo(() => foldTracebacks(entries), [entries]);

  const loadContext = async (anchor: LogEntry, n: number | undefined) => {
    if (!n) return;
    setContextLoading(true);
    try {
      // Agent/server rows carry no instance: scope the window by node instead.
      // A line is a row of the member that keeps it: its window comes from there.
      const win = await api.logsContext(anchor.instance, anchor.node, anchor.time_ms, anchor.id, n, n, anchor.member);
      setContext({ anchor, count: n, rows: win.items, matchIndex: win.match_index });
    } catch {
      setContext(null);
    } finally {
      setContextLoading(false);
    }
  };

  const toggleContext = (anchor: LogEntry) => {
    if (context && context.anchor.id === anchor.id && context.anchor.time_ms === anchor.time_ms && context.anchor.member === anchor.member) {
      setContext(null);
      return;
    }
    void loadContext(anchor, contextN ?? 5);
  };

  const toggleBlock = (key: string) => {
    setExpandedBlocks((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const prefix = instanceSearch === instance ? instanceSearch.toLowerCase() : "";
  const matchingInstances = prefix ? instanceOptions.filter(item => item.uuid.toLowerCase().startsWith(prefix)) : [];
  const shownInstances = matchingInstances.length
    ? [...matchingInstances, ...instanceOptions.filter(item => !item.uuid.toLowerCase().startsWith(prefix))]
    : instanceOptions;

  const pickInstance = (uuid: string) => {
    setInstance(uuid);
  };

  return (
    <div>
      <PageHeader title={t("title")} />
      <section aria-labelledby="logs-search-title">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 id="logs-search-title" className="platform-block-title mb-0">{t("search.title")}</h2>
          <div className="flex flex-wrap items-center justify-end gap-3">
            {total !== undefined && (
              <span className="text-label text-fg-subtle">
                {capped ? t("search.matchesCapped", { count: total }) : t("search.matches", { count: total })}
              </span>
            )}
            <Switch
              label={t("search.autoRefresh")}
              checked={auto}
              onCheckedChange={setAuto}
              className="gap-1.5 p-0 [&_[data-slot=switch-label]]:text-label [&_[data-slot=switch-label]]:text-fg-subtle"
            />
            <Button variant="tertiary" size="sm" leadingIcon={DownloadIcon} onClick={exportCsv} disabled={!entries.length}>
              {t("search.export")}
            </Button>
            {updatedAt && (
              <span className="text-label text-fg-subtle">{t("search.updated", { time: updatedAt.toLocaleTimeString() })}</span>
            )}
          </div>
        </div>
        <div className="flex flex-col gap-3 pt-3">
          <MemberCoverageNotice coverages={[coverage.search, coverage.histogram]} />
          <LogsHistogram buckets={histogram} onPick={pickBucket} />
          <form className="flex items-center gap-2" onSubmit={(e) => { e.preventDefault(); void runSearch(false); }}>
            <InputGroup className="flex-1">
              <InputGroupInput
                ref={searchInput}
                placeholder={t("search.placeholder")}
                aria-label={t("search.placeholder")}
                value={q}
                onChange={(e) => setQ(e.target.value)}
                onKeyDown={(e) => { if (e.key === "Enter" && (e.nativeEvent.isComposing || e.keyCode === 229)) e.preventDefault(); }}
              />
              {q && (
                <InputGroupAddon align="inline-end">
                  <InputGroupButton iconOnly className="[&_svg]:size-4!" aria-label={tCommon("picker.clear")} onClick={() => { setQ(""); searchInput.current?.focus(); }}>
                    <ConsoleIcon.close />
                  </InputGroupButton>
                </InputGroupAddon>
              )}
            </InputGroup>
            <Button type="submit" variant="primary" loading={loading}>{t("search.button")}</Button>
          </form>
          <div className="flex flex-wrap items-center gap-2">
            <Autocomplete.Root<string>
              mode="none"
              openOnInputClick
              autoHighlight={matchingInstances.length > 0}
              items={shownInstances.map(item => item.uuid)}
              value={instance ?? ""}
              onValueChange={(value, details) => {
                setInstance(value || undefined);
                if (details.reason === "input-change" || !value) setInstanceSearch(value);
              }}
            >
              <div ref={instanceAnchor} className="w-[220px] min-w-0">
                <ComboboxInput
                  placeholder={t("search.instancePlaceholder")}
                  aria-label={t("search.instancePlaceholder")}
                  showClear={!!instance}
                  clearAriaLabel={tCommon("picker.clear")}
                  triggerAriaLabel={tCommon("picker.open")}
                  onKeyDown={event => {
                    if (event.nativeEvent.isComposing || event.keyCode === 229) event.preventBaseUIHandler();
                    else if (event.key === "Tab") selectOnTab(event, instanceStatus !== "ready");
                    else keepChoiceOnEscape(event);
                  }}
                />
              </div>
              <ComboboxContent anchor={instanceAnchor} onMouseDown={event => event.preventDefault()}>
                <ComboboxEmpty>
                  {instanceStatus === "error"
                    ? <span role="alert" className="text-fg-danger">{t("search.instanceError")}</span>
                    : t(instanceStatus === "loading" ? "search.instanceLoading" : "search.instanceEmpty")}
                </ComboboxEmpty>
                <ComboboxList>
                  {shownInstances.map(item => <ComboboxItem key={item.uuid} value={item.uuid} title={item.uuid}>
                    {shortId(item.uuid)} · {item.state}
                  </ComboboxItem>)}
                </ComboboxList>
              </ComboboxContent>
            </Autocomplete.Root>
            {/* Nodes are searched on the server, not listed whole. */}
            <NodePicker
              allowClear
              style={{ minWidth: 160 }}
              placeholder={t("search.nodePlaceholder")}
              aria-label={t("search.nodePlaceholder")}
              value={node}
              onChange={(next) => setNode(next as string | undefined)}
            />
            <OptionSelect
              clearable
              className="min-w-[130px]"
              placeholder={t("search.levelPlaceholder")}
              aria-label={t("search.levelPlaceholder")}
              value={level}
              onChange={(v) => setLevel(v || undefined)}
              options={["info", "warn", "error", "fatal"].map((l) => ({ value: l, label: `≥ ${l}` }))}
            />
            <OptionSelect
              className="min-w-[130px]"
              aria-label={t("search.sourceLabel")}
              value={source || ALL_SOURCE}
              onChange={(v) => setSource(v === ALL_SOURCE ? "" : v)}
              options={[
                { value: "instance", label: t("search.sourceInstance") },
                { value: "node", label: t("search.sourceNode") },
                { value: "agent", label: t("search.sourceAgent") },
                { value: "server", label: t("search.sourceServer") },
                { value: ALL_SOURCE, label: t("search.sourceAll") },
              ]}
            />
            <LogsRangeControl
              range={range}
              window={absoluteWindow}
              onPreset={setRange}
              onWindow={(next) => { setAbsoluteWindow(next); setRange("custom"); }}
            />
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-label text-fg-subtle">{t("search.quick")}</span>
            {QUICK_CHIPS.map((c) => {
              const active = chips.includes(c);
              return (
                <Button
                  key={c}
                  data-testid={`log-quick-${c}`}
                  size="sm"
                  variant={active ? "primary" : "tertiary"}
                  aria-pressed={active}
                  onClick={() => setChips((prev) => (prev.includes(c) ? prev.filter((x) => x !== c) : [...prev, c]))}
                >
                  {c}
                </Button>
              );
            })}
          </div>
          {error && <p role="alert" className="m-0 text-body text-fg-danger">{t("search.error")}: {error.message}</p>}
          {context && (
            <Card className="border border-border-subtle">
              <CardHeader className="items-center gap-2 border-b border-border-subtle px-3 pt-3 pb-2">
                <CardTitle>{t("search.contextTitle", { count: context.count })}</CardTitle>
                <CardAction className="self-center">
                  <Button variant="tertiary" size="sm" onClick={() => setContext(null)}>{t("search.contextClose")}</Button>
                </CardAction>
              </CardHeader>
              <CardContent className="px-3 pt-3">
                <div className="mb-2 flex flex-wrap items-center gap-2">
                  <span className="text-label text-fg-subtle">{t("search.contextLines")}</span>
                  <OptionSelect
                    size="sm"
                    className="w-[90px]"
                    aria-label={t("search.contextLines")}
                    value={[5, 10, 20, 50, 100].includes(contextN ?? 0) ? String(contextN) : undefined}
                    placeholder={t("search.contextCustom")}
                    onChange={(v) => { const n = Number(v); setContextN(n); void loadContext(context.anchor, n); }}
                    options={[5, 10, 20, 50, 100].map((n) => ({ value: String(n), label: `± ${n}` }))}
                  />
                  <NumberInput
                    size="sm"
                    className="w-24"
                    aria-label={t("search.contextCustom")}
                    min={1}
                    max={1000}
                    value={contextN ?? null}
                    onChange={(v) => {
                      const n = typeof v === "number" ? v : undefined;
                      if (n != null && (n < 1 || n > 1000)) return;
                      setContextN(n);
                      if (n) void loadContext(context.anchor, n);
                    }}
                  />
                </div>
                <div className="dark" style={logSurfaceStyle}>
                  {context.rows.map((e, i) => (
                    <div
                      key={`${e.member ?? ""}-${e.time_ms}-${e.id}`}
                      className={`flex gap-3 border-l-[3px] px-2 py-0.5 whitespace-pre-wrap break-all ${i === context.matchIndex ? "border-warning-border bg-warning-surface-subtle" : "border-transparent"}`}
                    >
                      <span className="flex-none text-fg-subtle">{formatTimeSec(e.time_ms)}</span>
                      <span style={{ color: levelColor(e.level) || undefined }}>
                        <HighlightedLine line={e.line} tokens={i === context.matchIndex ? tokens : []} />
                      </span>
                    </div>
                  ))}
                </div>
              </CardContent>
            </Card>
          )}
          <div data-testid="log-rows" style={logSurfaceStyle} className="dark max-h-[560px] overflow-auto rounded-lg border border-border">
            {entries.length === 0 && !loading && <div className="p-8 text-center text-fg-subtle">{t("search.empty")}</div>}
            {blocks.map(({ entry: e, block }) => {
              const key = `${e.member ?? ""}-${e.instance}-${e.time_ms}-${e.id}`;
              return (
                <div key={key}>
                  <div data-testid="log-row" className="flex items-baseline gap-3 border-b border-border-subtle px-3 py-[3px] font-mono text-body whitespace-nowrap">
                    <span className="flex-none text-fg-subtle">{formatTimeSec(e.time_ms)}</span>
                    <button
                      type="button"
                      title={e.instance}
                      onClick={() => pickInstance(e.instance)}
                      className="w-[76px] flex-none cursor-pointer rounded-xs border-0 bg-transparent p-0 text-left font-mono text-fg-brand hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
                    >
                      {shortId(e.instance)}
                    </button>
                    {e.level && (
                      <span className="w-11 flex-none font-semibold" style={{ color: levelColor(e.level) }} data-testid="log-level">
                        {e.level}
                      </span>
                    )}
                    {block && block.frames.length > 0 ? (
                      <span className="flex flex-1 items-baseline gap-2">
                        <span style={{ color: levelColor("error") }}><HighlightedLine line={block.head.line} tokens={tokens} /></span>
                        <Button size="sm" variant="link" data-testid="traceback-toggle" onClick={() => toggleBlock(key)}>
                          {expandedBlocks.has(key)
                            ? t("traceback.collapse", { count: block.frames.length })
                            : t("traceback.expand", { count: block.frames.length })}
                        </Button>
                      </span>
                    ) : (
                      <span className="flex flex-1 items-baseline gap-2">
                        <span className="whitespace-pre-wrap break-all" style={{ color: levelColor(e.level) }}>
                          <HighlightedLine line={e.line} tokens={tokens} />
                        </span>
                        <Button
                          size="sm"
                          variant="link"
                          className="ml-auto flex-none"
                          data-testid="context-button"
                          loading={contextLoading && context?.anchor.id === e.id && context?.anchor.member === e.member}
                          onClick={() => toggleContext(e)}
                        >
                          {t("search.context")}
                        </Button>
                      </span>
                    )}
                  </div>
                  {block && expandedBlocks.has(key) && (
                    <div className="border-b border-border-subtle py-1 pr-3 pb-1.5 pl-[60px] font-mono text-body">
                      {block.frames.map((f) => (
                        <div key={`${f.member ?? ""}-${f.time_ms}-${f.id}`} className="whitespace-pre-wrap break-all" style={{ color: levelColor("error") }}>
                          {f.line}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="tertiary" size="sm" onClick={() => runSearch(false)} loading={loading}>{t("search.refresh")}</Button>
            {hasMore && (
              <Button variant="tertiary" size="sm" onClick={() => runSearch(true)} loading={loading}>{t("search.loadMore")}</Button>
            )}
          </div>
        </div>
      </section>
    </div>
  );
}
