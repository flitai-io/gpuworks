import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api, type CommunityCatalogItem, type CommunityCatalogPage, type CommunityCatalogQuery } from "../../api";
import { APIError } from "../../apiError";
import { catalogParams } from "../../api/communityTemplates";
import { TemplateDataTable, type TemplateColumn } from "./TemplateDataTable";
import { PAGE_SIZE_OPTIONS, loadColumnPrefs } from "../../components/resourceTable/columnPrefs";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { InputGroup, InputGroupAddon, InputGroupInput } from "../../components/ui/input-group";
import { FilterChips } from "../../ui-kit/FilterChips";
import { Notice } from "../../ui-kit/Notice";
import { formatTimeSec } from "../../i18n/datetime";
import { ClusterFitBadge } from "./ClusterFit";
import { RecordBar } from "./TemplateDetail";
import { OnlineRelease } from "./OnlineRelease";
import { releaseQuery, requestedRelease } from "./communityLinks";
import { Spinner } from "../../ui-kit/Spinner";
import { chipDisplayLabel, chipKey, normalizeCatalogChip } from "../inferenceTemplateFlat";
import { TemplateName, TemplateVersion } from "./TemplateName";
import { filterLabel, readFilter, readOperations, TemplateFilterPanel } from "./TemplateFilterPanel";
import { TemplateHardwareFilters } from "./TemplateHardwareFilters";
import { TemplateChipPicker } from "./TemplateChipPicker";
import { useTemplateChips } from "./useTemplateChips";
import { useVendorName } from "../../vendorName";

const emptyRows: CommunityCatalogItem[] = [];

function readQuery(params: URLSearchParams): CommunityCatalogQuery {
  const cursor = params.get("cursor");
  return {
    limit: !cursor && !params.has("limit") ? loadColumnPrefs("template-market", []).pageSize ?? 20
      : PAGE_SIZE_OPTIONS.find(size => String(size) === params.get("limit")) ?? 20,
    hub: params.get("hub") || undefined,
    model_key: params.get("model_key") || undefined,
    provider: readFilter(params, "provider"),
    operation: readOperations(params),
    q: params.get("q") || undefined,
    source: readFilter(params, "source").filter(key => key === "community" || key === "official"),
    engine: readFilter(params, "engine").map(name => name.toLowerCase()),
    gpu: readFilter(params, "gpu"),
    gpu_vendor: readFilter(params, "gpu_vendor"),
    compatible_only: params.get("compatible_only") === "true" || undefined,
    cursor: cursor || undefined,
    index_revision: cursor ? Number(params.get("index_revision")) : undefined,
  };
}

function searchFor(query: CommunityCatalogQuery) {
  return catalogParams(query, new URLSearchParams({ view: "market", limit: String(query.limit) }));
}

function PlanState({ plan }: { plan: CommunityCatalogItem }) {
  const { t } = useTranslation("inferenceTemplates");
  const state = plan.install_state;
  return <div className="grid justify-items-start gap-1">
    <Badge size="sm" status={state === "imported" ? "success" : state === "update_available" ? "info" : "neutral"}>
      {t(state === "imported" ? "catalog.imported" : state === "update_available" ? "catalog.update" :
        state === "not_imported" ? "catalog.absent" : "catalog.uncertain")}
    </Badge>
    {plan.local && state !== "imported" &&
      <span className="text-label text-fg-muted">{t("catalog.installedVersion", { version: plan.local.version })}</span>}
  </div>;
}

export default function TemplateMarket({ compact, addingChip, setAddingChip }: {
  compact: boolean;
  addingChip: boolean;
  setAddingChip: (open: boolean) => void;
}) {
  const { t, i18n } = useTranslation("inferenceTemplates");
  const vendorName = useVendorName();
  const [search, setSearch] = useSearchParams();
  const list = new URLSearchParams(search);
  list.delete("market_release");
  const listQuery = list.toString();
  const query = useMemo(() => readQuery(new URLSearchParams(listQuery)), [listQuery]);
  const selection = search.get("market_release");
  const { state } = useLocation();
  const [saving, setSaving] = useState(false);
  const restoreFocus = useRef<string | null>(null);
  const redirect = useRef(setSearch);
  redirect.current = setSearch;
  const [filtersOpen, setFiltersOpen] = useState(true);
  const [draft, setDraft] = useState(query.q ?? "");
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => {
    setDraft(search.get("q") ?? "");
    return () => window.clearTimeout(timer.current);
  }, [search]);
  const { chips, chipsReady, savedCustomChips, catalogChips, detectedKeys, loadChips, saveChips } = useTemplateChips();
  const [chipError, setChipError] = useState(false);
  const [chipRetry, setChipRetry] = useState(0);
  const retryChips = () => {
    setChipError(false);
    setChipRetry(count => count + 1);
  };
  useEffect(() => {
    let current = true;
    loadChips(() => current).catch(() => { if (current) setChipError(true); });
    return () => { current = false; };
  }, [chipRetry]);
  const pool = useMemo(() => [...chips, ...savedCustomChips, ...catalogChips.map(normalizeCatalogChip)],
    [chips, savedCustomChips, catalogChips]);
  const selected = (query.gpu ?? []).map(name => ({
    name, chip: pool.find(chip => chip.name.toLowerCase() === name.toLowerCase() || chipDisplayLabel(chip).toLowerCase() === name.toLowerCase()),
  }));
  const active = selected.flatMap(item => item.chip ? [item.chip] : []);
  const visibleChips = [...new Set([...chips, ...active])];
  const [retry, setRetry] = useState(0);
  const [changed, setChanged] = useState(false);
  const open = useCallback((plan: CommunityCatalogItem) => {
    window.clearTimeout(timer.current);
    const next = new URLSearchParams(listQuery);
    restoreFocus.current = releaseQuery(plan).toString();
    next.set("market_release", restoreFocus.current);
    setSearch(next, { replace: selection !== null, state: { fromMarket: true } });
  }, [listQuery, selection, setSearch]);
  const [result, setResult] = useState<{ key: string; data?: CommunityCatalogPage; error?: Error }>();
  const key = listQuery + "/" + retry;
  const current = result?.key === key ? result : undefined;
  const data = current?.data;
  const refresh = () => {
    if (chipError) retryChips();
    setRetry(count => count + 1);
  };
  const options = result?.data;
  const engines = new Set(options?.engines ?? options?.items.map(item => item.engine).filter(Boolean));
  for (const engine of query.engine ?? []) engines.add(engine);
  const apply = (patch: Partial<CommunityCatalogQuery>) => {
    window.clearTimeout(timer.current);
    setChanged(false);
    const params = searchFor({ ...query, q: draft, ...patch, cursor: undefined, index_revision: undefined });
    if (params.toString() === search.toString()) refresh();
    else setSearch(params, { replace: true });
  };
  useEffect(() => {
    const controller = new AbortController();
    const request = query;
    api.community.plans(request, controller.signal).then(data => {
      if (!controller.signal.aborted) setResult({ key, data });
    }, (error: Error) => {
      if (controller.signal.aborted) return;
      if (request.cursor && error instanceof APIError && ["COMMUNITY_CATALOG_CHANGED", "LIST_PAGE_INVALID"].includes(error.code)) {
        setChanged(true);
        redirect.current(searchFor({ ...request, cursor: undefined, index_revision: undefined }), { replace: true });
      } else setResult({ key, error });
    });
    return () => controller.abort();
  }, [key, query]);

  // A cursor page is not known until the server returns it. Resolve its
  // boundary row before opening a new session or requesting a preview.
  const boundary = selection === "" && state?.fromMarket && data?.items.length
    ? data.items[state.previous ? data.items.length - 1 : 0] : undefined;
  useEffect(() => {
    if (boundary) open(boundary);
  }, [boundary, open]);
  const expired = data?.expired;
  const columns = useMemo<TemplateColumn<CommunityCatalogItem>[]>(() => {
    const source = (plan: CommunityCatalogItem) => (
      <Badge size="sm" color={plan.source === "official" ? "blue" : "gray"}>
        {t(plan.source === "official" ? "market.official" : "market.community")}
      </Badge>
    );
    return [
      { id: "spec_name", role: "name", header: t("market.spec"), size: 292, cell: ({ row: { original: plan } }) => {
        const title = (i18n.language.startsWith("zh") ? plan.title_zh : plan.title_en)
          || plan.title_en || plan.title_zh || plan.model_key.split("/").pop();
        return <div className="grid min-w-0 grid-cols-1 justify-items-start gap-1">
          <TemplateName modelID={plan.model_key}>
            <Button variant="link" className="max-w-full" labelClassName="line-clamp-2 text-left whitespace-normal [overflow-wrap:anywhere]"
              ref={restoreFocus.current === releaseQuery(plan).toString() ? node => {
                if (node && restoreFocus.current) {
                  restoreFocus.current = null;
                  node.focus({ preventScroll: true });
                  node.scrollIntoView?.({ block: "nearest" });
                }
              } : undefined}
              title={title} disabled={expired} onClick={() => open(plan)}>{title}</Button>
          </TemplateName>
          {plan.recommended && <Badge size="sm" color="blue">{t("catalog.recommended")}</Badge>}
        </div>;
      }, compactDetails: plan => <>
        <div className="flex flex-wrap items-center gap-2 text-label">{source(plan)} {plan.publisher_id} · {plan.version}</div>
        <span className="text-label text-fg-muted">{plan.engine} · {plan.quantization}</span>
        <div className="flex flex-wrap gap-2"><ClusterFitBadge fit={plan.gpu_match} /><PlanState plan={plan} /></div>
      </> },
      { id: "publisher_id", header: t("market.publisher"), size: 120, cell: ({ row: { original: plan } }) =>
        <div className="grid justify-items-start gap-1"><span className="max-w-full truncate" title={plan.publisher_id}>{plan.publisher_id}</span>{source(plan)}</div> },
      { id: "engine", header: t("catalog.engine"), size: 100, cell: ({ row: { original: plan } }) =>
        <>{plan.engine}<span className="resource-table-sub">{plan.quantization}</span></> },
      { id: "version", header: t("market.version"), size: 160, cell: ({ row: { original: plan } }) => <TemplateVersion version={plan.version} /> },
      { id: "gpu_match", header: t("catalog.fit"), size: 108, cell: ({ row: { original: plan } }) => <ClusterFitBadge fit={plan.gpu_match} /> },
      { id: "install_state", header: t("catalog.version"), size: 120, cell: ({ row: { original: plan } }) => <PlanState plan={plan} /> },
    ];
  }, [expired, i18n.language, t, open]);

  if (selection !== null) {
    const items = data?.items ?? [];
    const index = items.findIndex(item => releaseQuery(item).toString() === selection);
    const selected = items[index];
    const release = selected && requestedRelease(releaseQuery(selected));
    const offset = ((data?.page ?? 1) - 1) * query.limit;
    const move = (target: number) => {
      const row = items[target - offset];
      if (row) return open(row);
      if (!data) return;
      const previous = target < offset;
      const cursor = previous ? data.previous_cursor : data.next_cursor;
      if (!cursor && !(previous && data.page === 2)) return;
      const next = searchFor({ ...query, cursor: cursor || undefined, index_revision: cursor ? data.index_revision : undefined });
      next.set("market_release", "");
      setSearch(next, { replace: true, state: { fromMarket: true, previous } });
    };
    return <div className="template-record-page">
      <RecordBar source="market" busy={saving} close={() => setSearch(listQuery, { replace: true })}
        position={state?.fromMarket && index >= 0 ? { index: offset + index, count: data?.total ?? items.length, move } : undefined} />
      {!current || boundary ? <Spinner label={t("flow.loading")} /> :
        !expired && selected && release && release !== "invalid" ?
          <OnlineRelease key={selection} release={release} expected={selected} setSaving={setSaving} /> :
          <Notice tone="warning" title={current.error?.message || t(expired ? "catalog.expired" : "market.invalidLink")}
            action={<Button variant="ghost" onClick={refresh}>{t("flat.retry")}</Button>} />}
    </div>;
  }
  return <section className="grid min-w-0 gap-3">
    <TemplateFilterPanel open={filtersOpen} onOpenChange={setFiltersOpen}
      summary={[...(query.gpu_vendor ?? []).map(vendorName), ...selected.map(({ chip, name }) => chip ? chipDisplayLabel(chip) : name)]}
      providers={{ counts: new Map(Object.entries(options?.provider_counts ?? {})), value: query.provider ?? [], onChange: provider => apply({ provider }) }}
      operations={{ counts: new Map(Object.entries(options?.operation_counts ?? {})), value: query.operation ?? [], onChange: operation => apply({ operation }) }}
      onClear={() => apply({ provider: undefined, gpu: undefined, gpu_vendor: undefined, operation: undefined, engine: undefined })}
      engines={{ options: [...engines].sort(), value: query.engine ?? [], onChange: engine => apply({ engine }) }}>
      {chipError ? <Notice tone="warning" title={t("catalog.chipError")}
        action={<Button variant="ghost" onClick={retryChips}>{t("catalog.retryChips")}</Button>} /> :
        <TemplateHardwareFilters chips={visibleChips} detectedKeys={detectedKeys} value={active.map(chipKey)}
          selectedVendors={query.gpu_vendor} vendorCounts={new Map(Object.entries(options?.gpu_vendor_counts ?? {}))}
          onChoose={chipsReady ? () => setAddingChip(true) : undefined}
          onChange={(keys, gpu_vendor) => apply({ gpu_vendor, gpu: keys.map(key => visibleChips.find(chip => chipKey(chip) === key)!.name) })} />}
    </TemplateFilterPanel>
    {addingChip && chipsReady && <TemplateChipPicker catalog={catalogChips} existing={chips} customChips={savedCustomChips}
      detectedKeys={detectedKeys} onClose={() => setAddingChip(false)} onApply={(selected, migrations, custom) => {
        const retained = saveChips(selected, custom);
        if (active.length) {
          const gpu = active.flatMap(chip => {
            const key = migrations?.[chipKey(chip)] ?? chipKey(chip);
            if (!retained.has(key)) return [];
            return selected.find(item => chipKey(item) === key)?.name ?? chip.name;
          });
          if (gpu.length !== active.length || gpu.some((name, i) => name !== active[i].name)) apply({ gpu });
        }
        setAddingChip(false);
      }} />}
    {changed && <Notice title={t("catalog.changed")} />}
    {(data?.expired || data?.sync_failed) && <Notice tone="warning" title={t(data.expired ? "catalog.expired" : "catalog.failed")}
      action={<Button variant="ghost" onClick={() => apply({})}>{t("catalog.refresh")}</Button>} />}
    <TemplateDataTable tableId="template-market" getRowId={row => row.plan_id} columns={columns} compact={compact}
      market={{ pageIndex: (options?.page ?? 1) - 1, pageSize: query.limit, total: options?.total ?? 0,
        disabled: !data || draft !== (query.q ?? ""),
        onChange: ({ pageIndex, pageSize }) => {
          if (!data) return;
          if (pageSize !== query.limit) return apply({ limit: pageSize });
          const cursor = pageIndex === 0 ? undefined : pageIndex < data.page - 1 ? data.previous_cursor :
            pageIndex === data.page ? data.next_cursor : data.last_cursor;
          if (pageIndex > 0 && !cursor) return;
          setChanged(false);
          setSearch(searchFor({ ...query, cursor: cursor ?? undefined, index_revision: cursor ? data.index_revision : undefined }));
        } }}
      toolbar={<>
        <FilterChips<"official" | "community"> multiple label={t("market.source")} value={query.source ?? []} allLabel={t("catalog.all")}
          items={[{ value: "official", label: filterLabel("source", "official", t("market.official")) },
            { value: "community", label: filterLabel("source", "community", t("market.community")) }]}
          onChange={source => apply({ source })} />
        <label className="flex cursor-pointer items-center gap-2 text-body">
          <Checkbox checked={!!query.compatible_only} onCheckedChange={value => apply({ compatible_only: value || undefined })} />
          {t("catalog.compatible")}
        </label>
        <InputGroup className="w-72 max-w-full" role="search">
          <InputGroupAddon><ConsoleIcon.search size={16} aria-hidden /></InputGroupAddon>
          <InputGroupInput aria-label={t("catalog.search")} placeholder={t("catalog.searchHint")}
            value={draft} onChange={event => {
              const q = event.target.value;
              setDraft(q);
              window.clearTimeout(timer.current);
              if (q !== (query.q ?? "")) timer.current = window.setTimeout(() => apply({ q }), 300);
            }} onKeyDown={event => { if (event.key === "Enter" && !event.nativeEvent.isComposing) apply({}); }} />
        </InputGroup>
      </>}
      toolbarExtra={options && <span className="text-label text-fg-muted">
        {t("views.lastVerified")} {options.last_verified_at ? formatTimeSec(options.last_verified_at) : t("market.unknown")}
      </span>}
      data={data?.items ?? emptyRows} loading={!current} error={current?.error} onRefresh={refresh}
      emptyDescription={t(query.q || query.engine?.length || query.gpu?.length || query.gpu_vendor?.length || query.provider?.length || query.operation?.length || query.compatible_only || query.source?.length ? "catalog.filterEmpty" : "views.marketEmpty")} />
  </section>;
}
