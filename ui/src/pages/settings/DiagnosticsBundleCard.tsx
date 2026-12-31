import { TableAction } from "@/components/resourceTable/TableAction";
import { message } from "../../ui-kit/feedback";
import { FramedTable } from "../../ui-kit/FramedTable";
import { DisabledScope } from "../../ui-kit/DisabledScope";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { Spinner } from "../../ui-kit/Spinner";
import { Switch } from "../../ui-kit/Switch";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { TableHeader, TableHead, TableBody, TableRow, TableCell } from "../../components/ui/table";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { useEffect, useMemo, useState } from "react";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../api";
import { apiErrorText, productMessageText } from "../../apiError";
import { CheckStatusBadge } from "../../checkStatus";
import { useIsAdmin } from "../../components/useIsAdmin";
import { formatBytes } from "../../format";
import { nodeDisplayName } from "../../nodeDisplay";
import { diagnosticsBundleDownloadURL, type DiagnosticsBundle, type DiagnosticsBundleItem, type DiagnosticsSuggestedScope } from "../../diagnosticsApi";
import { DateTimeRange, type InstantRange } from "../../ui-kit/DateTimeRange";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { DiagnosticsBundleScopeNotice, ScopeTagList } from "./DiagnosticsBundleScope";
import { Checkbox } from "../../components/ui/checkbox";
import SettingsSection from "./SettingsSection";


// The windows offered besides a custom range, in hours.
const WINDOW_HOURS = [1, 6, 24];

function collectionWindow(choice: string, range: InstantRange | null) {
  const end = dayjs();
  const bounds = choice === "custom" ? range && [dayjs(range.from), dayjs(range.to)] : [end.subtract(Number(choice), "hour"), end];
  return bounds && { from: bounds[0].toISOString().replace(/\.\d+Z$/, "Z"), to: bounds[1].toISOString().replace(/\.\d+Z$/, "Z") };
}

function when(iso?: string): string {
  return iso ? dayjs(iso).format("YYYY-MM-DD HH:mm:ss") : "—";
}

function stateColor(state: string) {
  return state === "ready" ? "success" : state === "running" ? "info" : state === "failed" ? "danger" : "neutral";
}

function sameNumbers(a: number[], b: number[]): boolean {
  return a.length === b.length && a.every((v, i) => v === b[i]);
}

function sameStrings(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((v, i) => v === b[i]);
}

/**
 * DiagnosticsBundleCard collects the installation's logs, debug sessions and
 * the related records into one archive to download and send to support.
 */
export default function DiagnosticsBundleCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const bundles = usePolling(() => api.diagnosticsBundles(), 5000);
  const deployments = usePolling(() => api.deployments(), 60000);
  const nodes = usePolling(() => api.nodes(), 60000);
  const [chosenWindow, setWindowChoice] = useState<string>();
  const [range, setRange] = useState<InstantRange | null>(null);
  const [deploymentIDs, setDeploymentIDs] = useState<number[]>([]);
  const [nodeUUIDs, setNodeUUIDs] = useState<string[]>([]);
  const [doctor, setDoctor] = useState(true);
  const [busy, setBusy] = useState(false);

  const limits = bundles.data?.limits;
  const windowChoice = chosenWindow ?? String((limits?.default_window_seconds ?? 86400) / 3600);
  const [checkedScope, setCheckedScope] = useState("");
  const scopeKey = JSON.stringify([deploymentIDs, windowChoice, range]);
  const scope = usePolling(async () => {
    const bounds = collectionWindow(windowChoice, range);
    const result = bounds && deploymentIDs.length ? await api.diagnosticRequestScope(bounds.from, bounds.to) : null;
    return { key: scopeKey, available: deploymentIDs.some(id => result?.deployment_ids.includes(id)) };
  }, deploymentIDs.length ? 30000 : 0, [scopeKey]);
  const rawAvailable = !scope.error && scope.data?.key === scopeKey && scope.data.available;
  const rawConsent = rawAvailable && checkedScope === scopeKey;
  function clearConsent() {
    setCheckedScope("");
  }
  const [suggested, setSuggested] = useState<DiagnosticsSuggestedScope>();
  const hasSuggested = Boolean(suggested && (suggested.deployment_ids.length > 0 || suggested.node_uuids.length > 0));
  const silent = bundles.data?.unavailable_members ?? [];
  const clustered = (bundles.data?.bundles ?? []).some((b) => b.member);
  const running = (bundles.data?.bundles ?? []).some((b) => b.state === "running");

  useEffect(() => {
    let alive = true;
    api.diagnosticsSuggestedScope().then((scope) => {
      if (alive) setSuggested(scope);
    }, () => undefined);
    return () => { alive = false; };
  }, []);

  const deploymentNameByID = useMemo(() => {
    const map = new Map<number, string>();
    for (const d of deployments.data?.items ?? []) {
      map.set(d.id, d.name);
    }
    return map;
  }, [deployments.data]);

  const nodeNameByUUID = useMemo(() => {
    const map = new Map<string, string>();
    for (const n of nodes.data?.items ?? []) {
      map.set(n.uuid, nodeDisplayName(n));
    }
    return map;
  }, [nodes.data]);

  const usingSuggested = Boolean(
    hasSuggested &&
    suggested &&
    sameNumbers(deploymentIDs, suggested.deployment_ids) &&
    sameStrings(nodeUUIDs, suggested.node_uuids),
  );
  const scopeEmpty = deploymentIDs.length === 0 && nodeUUIDs.length === 0;
  const suggestedHours = Math.max(1, Math.round((suggested?.window_seconds ?? 86400) / 3600));

  const applySuggested = () => {
    if (!suggested) return;
    clearConsent();
    setDeploymentIDs(suggested.deployment_ids);
    setNodeUUIDs(suggested.node_uuids);
  };

  const clearScope = () => {
    clearConsent();
    setDeploymentIDs([]);
    setNodeUUIDs([]);
  };

  const start = async () => {
    const bounds = collectionWindow(windowChoice, range);
    if (!bounds) {
      message.error(t("diagnostics.bundle.rangeRequired"));
      return;
    }
    setBusy(true);
    try {
      await api.startDiagnosticsBundle({
        ...bounds, deployment_ids: deploymentIDs, node_uuids: nodeUUIDs, doctor: doctor && nodeUUIDs.length > 0,
        include_request_bodies: !!rawConsent,
      });
      clearScope();
      message.success(t("diagnostics.bundle.started"));
      await bundles.refresh();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy(false);
    }
  };

  const failure = (b: DiagnosticsBundle) => (b.code ? productMessageText(tCommon, { code: b.code, params: b.params, message: b.error ?? "" }) : b.error || "—");
  const itemNote = (item: DiagnosticsBundleItem) => item.code ? <>
    {productMessageText(tCommon, { code: item.code, params: item.params, message: item.message ?? "" })}
    {item.evidence && <>{" "}<code>{item.evidence}</code></>}
  </> : null;

  const renderScopeCell = (b: DiagnosticsBundle) => {
    const depCount = b.deployment_ids?.length ?? 0;
    const nodeCount = b.node_uuids?.length ?? 0;
    const instCount = b.instance_uuids?.length ?? 0;
    if (depCount === 0 && nodeCount === 0 && instCount === 0) {
      return <Badge size="sm" color="orange">{t("diagnostics.bundle.scopeServerOnly")}</Badge>;
    }
    return <span className="whitespace-normal">{t("diagnostics.bundle.scopeCounts", { deployments: depCount, nodes: nodeCount })}</span>;
  };

  const renderExpandedScope = (b: DiagnosticsBundle) => {
    const depNames = (b.deployment_ids ?? []).map((id) => deploymentNameByID.get(id) ?? `#${id}`);
    const nodeNames = (b.node_uuids ?? []).map((uuid) => nodeNameByUUID.get(uuid) ?? uuid.slice(0, 12));
    if (depNames.length === 0 && nodeNames.length === 0) {
      return <DiagnosticsBundleScopeNotice label={t("diagnostics.bundle.scopeServerOnly")} />;
    }
    return (
      <div className="mb-2">
        <ScopeTagList label={t("diagnostics.bundle.scopeDeploymentsLabel", { count: depNames.length })} names={depNames} />
        <ScopeTagList label={t("diagnostics.bundle.scopeNodesLabel", { count: nodeNames.length })} names={nodeNames} />
      </div>
    );
  };

  const columns: ResourceColumn<DiagnosticsBundle>[] = [
    { key: "created_at", role: "name", title: t("diagnostics.bundle.createdAt"), width: 240,
      render: (_, b) => <span className="whitespace-normal break-all">{when(b.created_at)} · {b.requested_by || "—"}</span> },
    { key: "window", title: t("diagnostics.bundle.window"), width: 340,
      render: (_, b) => <span className="whitespace-normal">{when(b.from)} – {when(b.to)}</span> },
    { key: "scope", title: t("diagnostics.bundle.scope"), width: 180, render: (_, b) => renderScopeCell(b) },
  ];
  if (clustered) columns.push({ key: "member", title: t("diagnostics.bundle.member"), width: 180,
    render: (_, b) => <span className="whitespace-normal break-all">{b.member || "—"}</span> });
  columns.push(
    { key: "state", title: t("diagnostics.bundle.state"), width: 120,
      render: (_, b) => <Badge status={stateColor(b.state)}>{t(`diagnostics.bundle.bundleState.${b.state}`)}</Badge> },
    { key: "size", title: t("diagnostics.bundle.size"), width: 160,
      render: (_, b) => <span className="whitespace-normal break-all">{b.state === "ready" ? formatBytes(b.size_bytes) : failure(b)}</span> },
    { key: "download", role: "actions", width: 100,
      render: (_, b) => b.state === "ready" && <TableAction icon="download" label={t("diagnostics.bundle.download")} href={diagnosticsBundleDownloadURL(b.id)} /> },
  );

  return (
    <SettingsSection id="diagnostics-bundle" title={t("diagnostics.bundle.title")}>
      <p className="mb-4 text-fg-muted">{t("diagnostics.bundle.description")} <HelpTip content={t("diagnostics.bundle.descriptionHelp", { days: limits?.keep_days ?? 7 })} /></p>
      {bundles.error && <Notice tone="danger" title={apiErrorText(tCommon, bundles.error)} className="mb-3" />}
      {silent.length > 0 && <div style={{ marginBottom: 12 }}><Notice tone="warning" title={t("diagnostics.bundle.unavailableMembers", { members: silent.join(", ") })} /></div>}
      <DisabledScope disabled={!isAdmin}><div className="flex flex-col gap-4">
        <div className="flex items-start flex-wrap gap-4">
          <div className="flex flex-col gap-1.5">
            <span className="text-body">{t("diagnostics.bundle.window")}</span>
            <OptionSelect
              aria-label={t("diagnostics.bundle.window")}
              style={{ width: 180 }}
              value={windowChoice}
              onChange={choice => { setWindowChoice(choice); clearConsent(); }}
              options={[
                ...WINDOW_HOURS.map((h) => ({ value: String(h), label: t("diagnostics.bundle.lastHours", { count: h }) })),
                { value: "custom", label: t("diagnostics.bundle.custom") },
              ]}
            />
          </div>
          {windowChoice === "custom" && (
            <div className="flex flex-col gap-1.5">
              <span className="text-body">{t("diagnostics.bundle.range")}</span>
              <DateTimeRange label={t("diagnostics.bundle.range")} disabled={!isAdmin} value={range} onChange={v => { setRange(v); clearConsent(); }} onClear={() => { setRange(null); clearConsent(); }} defaultOpen={!range}
                startFrom={{ from: Date.now() - 3_600_000, to: Date.now() }} />
            </div>
          )}
        </div>
        <div className="flex flex-col gap-1.5">
          <span className="text-body">{t("diagnostics.bundle.deployments")}</span>
          <MultiSelect
            aria-label={t("diagnostics.bundle.deployments")}
            placeholder={t("diagnostics.bundle.deploymentPlaceholder")}
            className="max-h-24 overflow-y-auto"
            value={deploymentIDs.map(String)}
            onChange={(ids) => { clearConsent(); setDeploymentIDs(ids.map(Number)); }}
            options={(deployments.data?.items ?? []).map((d) => ({ value: String(d.id), label: d.name }))}
          />
          <span className="text-label text-fg-muted">{t("diagnostics.bundle.deploymentsHint")} <HelpTip content={t("diagnostics.bundle.deploymentsHelp")} /></span>
        </div>
        <div className="flex flex-col gap-1.5">
          <span className="text-body">{t("diagnostics.bundle.nodes")}</span>
          <MultiSelect
            aria-label={t("diagnostics.bundle.nodes")}
            placeholder={t("diagnostics.bundle.nodePlaceholder")}
            className="max-h-24 overflow-y-auto"
            value={nodeUUIDs}
            onChange={(ids) => { clearConsent(); setNodeUUIDs(ids); }}
            options={(nodes.data?.items ?? []).map((n) => ({ value: n.uuid, label: nodeDisplayName(n) }))}
          />
          <span className="text-label text-fg-muted">{t("diagnostics.bundle.nodesHelp", { max: limits?.max_nodes ?? 64 })}</span>
        </div>
        {(hasSuggested || !scopeEmpty) && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-label text-fg-muted">
              {hasSuggested && suggested
                ? t(
                    suggested.failed_deployment_ids.length > 0
                      ? "diagnostics.bundle.suggestedFailedHint"
                      : "diagnostics.bundle.suggestedActiveHint",
                    { hours: suggestedHours },
                  )
                : null}
            </span>
            <div className="flex items-center gap-2">
              {hasSuggested && !usingSuggested && (
                <Button size="xs" variant="secondary" onClick={applySuggested} disabled={!isAdmin}>
                  {t("diagnostics.bundle.useSuggested")}
                </Button>
              )}
              {!scopeEmpty && (
                <Button size="xs" variant="tertiary" onClick={clearScope} disabled={!isAdmin}>
                  {t("diagnostics.bundle.clearScope")}
                </Button>
              )}
            </div>
          </div>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Switch label={t("diagnostics.bundle.doctor")} disabled={!isAdmin || !nodeUUIDs.length}
            checked={nodeUUIDs.length > 0 && doctor} onCheckedChange={setDoctor} />
          <span className="text-label text-fg-muted">{t(nodeUUIDs.length ? "diagnostics.bundle.doctorHint" : "diagnostics.bundle.doctorNeedsNodes")}</span>
        </div>
        <div className="rounded-md border-s-2 border-border bg-surface-base px-3 py-2 text-body text-fg-muted" aria-live="polite">
          <div className="mb-1 font-medium text-fg-default">{t("diagnostics.bundle.scopeTitle")}</div>
          {scopeEmpty ? t("diagnostics.bundle.emptyScope") :
            <div>{t("diagnostics.bundle.platform")} {deploymentIDs.length > 0 && t("diagnostics.bundle.deploymentScope")} {nodeUUIDs.length > 0 && t(doctor ? "diagnostics.bundle.nodeDoctorScope" : "diagnostics.bundle.nodeScope")}</div>}
          <div>{t(nodeUUIDs.length ? "diagnostics.bundle.debugNodes" : "diagnostics.bundle.debugServer")}</div>
        </div>
        {scope.error && deploymentIDs.length > 0 && <Notice tone="danger" title={apiErrorText(tCommon, scope.error)} />}
        {rawAvailable && <div className="flex items-center gap-1">
          <label className="inline-flex items-center gap-2">
            <Checkbox disabled={!isAdmin} checked={!!rawConsent} aria-label={t("diagnostics.bundle.includeRaw")} onCheckedChange={value => { setCheckedScope(value ? scopeKey : ""); }} />
            {t("diagnostics.bundle.includeRaw")}
          </label>
          <HelpTip content={t("diagnostics.bundle.rawHelp")} />
        </div>}
        <ConfirmPopover title={t(scopeEmpty ? "diagnostics.bundle.startConfirmEmpty" : "diagnostics.bundle.startConfirm")} onConfirm={start} trigger={
          <Button className="self-start" aria-live="polite" disabled={!isAdmin || running || busy} aria-busy={busy || running}>
            {(busy || running) ? <Spinner label={running ? t("diagnostics.bundle.running") : t("diagnostics.bundle.start")} /> : t("diagnostics.bundle.start")}
          </Button>
        } />
      </div></DisabledScope>
      <div className="mt-4">
        <ResourceTable<DiagnosticsBundle>
          tableId="diagnostics-bundles"
          rowKey="id"
          columns={columns}
          data={bundles.data?.bundles ?? []}
          embedded
          pagination={false}
          loading={bundles.loading && !bundles.data}
          emptyDescription={t("diagnostics.bundle.empty")}
          expandable={{ expandedRowRender: (b) => {
            const scope = renderExpandedScope(b);
            if (b.items_omitted) return <>{scope}{t("diagnostics.bundle.itemsOmitted", { member: b.member })}</>;
            if (!b.items.length) return <>{scope}{tCommon("dataTable.empty")}</>;
            return <>
              {scope}
              <FramedTable>
                <TableHeader><TableRow>
                  <TableHead>{t("diagnostics.bundle.item")}</TableHead>
                  <TableHead>{t("diagnostics.bundle.state")}</TableHead>
                  <TableHead>{t("diagnostics.bundle.size")}</TableHead>
                  <TableHead>{t("diagnostics.bundle.note")}</TableHead>
                </TableRow></TableHeader>
                <TableBody>{b.items.map((it) => <TableRow key={it.path}>
                  <TableCell>{it.path}</TableCell>
                  <TableCell><CheckStatusBadge status={it.status} /></TableCell>
                  <TableCell>{formatBytes(it.bytes)}</TableCell>
                  <TableCell>{itemNote(it)}</TableCell>
                </TableRow>)}</TableBody>
              </FramedTable>
            </>;
          } }}
        />
      </div>
    </SettingsSection>
  );
}
