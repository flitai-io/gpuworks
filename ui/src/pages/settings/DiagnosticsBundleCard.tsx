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
import { useEffect, useMemo, useRef, useState } from "react";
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
import SettingsSection from "./SettingsSection";


// The windows offered besides a custom range, in hours.
const WINDOW_HOURS = [1, 6, 24];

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
  const scopeInitialized = useRef(false);

  const limits = bundles.data?.limits;
  const windowChoice = chosenWindow ?? String((limits?.default_window_seconds ?? 86400) / 3600);
  const [suggested, setSuggested] = useState<DiagnosticsSuggestedScope>();
  const hasSuggested = Boolean(suggested && (suggested.deployment_ids.length > 0 || suggested.node_uuids.length > 0));
  const silent = bundles.data?.unavailable_members ?? [];
  const clustered = (bundles.data?.bundles ?? []).some((b) => b.member);
  const running = (bundles.data?.bundles ?? []).some((b) => b.state === "running");

  // Asked once when the card opens. Without an answer nothing is pre-selected,
  // and the confirmation says what an empty selection collects.
  useEffect(() => {
    let alive = true;
    api.diagnosticsSuggestedScope().then((scope) => {
      if (!alive || !scope) return;
      setSuggested(scope);
      if (scopeInitialized.current) return;
      scopeInitialized.current = true;
      setDeploymentIDs(scope.deployment_ids);
      setNodeUUIDs(scope.node_uuids);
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
    scopeInitialized.current = true;
    setDeploymentIDs(suggested.deployment_ids);
    setNodeUUIDs(suggested.node_uuids);
  };

  const clearScope = () => {
    scopeInitialized.current = true;
    setDeploymentIDs([]);
    setNodeUUIDs([]);
  };

  const start = async () => {
    let from: string | undefined;
    let to: string | undefined;
    if (windowChoice === "custom") {
      if (!range) {
        message.error(t("diagnostics.bundle.rangeRequired"));
        return;
      }
      [from, to] = [new Date(range.from).toISOString(), new Date(range.to).toISOString()];
    } else {
      const end = dayjs();
      [from, to] = [end.subtract(Number(windowChoice), "hour").toISOString(), end.toISOString()];
    }
    setBusy(true);
    try {
      await api.startDiagnosticsBundle({ from: from.replace(/\.\d+Z$/, "Z"), to: to.replace(/\.\d+Z$/, "Z"), deployment_ids: deploymentIDs, node_uuids: nodeUUIDs, doctor });
      message.success(t("diagnostics.bundle.started"));
      await bundles.refresh();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy(false);
    }
  };

  const failure = (b: DiagnosticsBundle) => (b.code ? productMessageText(tCommon, { code: b.code, message: b.error ?? "" }) : b.error || "—");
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
    <SettingsSection title={t("diagnostics.bundle.title")}>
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
              onChange={setWindowChoice}
              options={[
                ...WINDOW_HOURS.map((h) => ({ value: String(h), label: t("diagnostics.bundle.lastHours", { count: h }) })),
                { value: "custom", label: t("diagnostics.bundle.custom") },
              ]}
            />
          </div>
          {windowChoice === "custom" && (
            <div className="flex flex-col gap-1.5">
              <span className="text-body">{t("diagnostics.bundle.range")}</span>
              <DateTimeRange label={t("diagnostics.bundle.range")} disabled={!isAdmin} value={range} onChange={setRange} onClear={() => setRange(null)} defaultOpen={!range}
                startFrom={{ from: Date.now() - 3_600_000, to: Date.now() }} />
            </div>
          )}
          <div className="flex flex-col gap-1.5">
            <span className="text-body">{t("diagnostics.bundle.doctor")}</span>
            <Switch disabled={!isAdmin} labelVisibility="sr-only" label={t("diagnostics.bundle.doctor")} checked={doctor} onCheckedChange={setDoctor} />
            <span className="text-label text-fg-muted">{t("diagnostics.bundle.doctorHint")}</span>
          </div>
        </div>
        <div className="flex flex-col gap-1.5">
          <span className="text-body">{t("diagnostics.bundle.deployments")}</span>
          <MultiSelect
            aria-label={t("diagnostics.bundle.deployments")}
            className="max-h-24 overflow-y-auto"
            value={deploymentIDs.map(String)}
            onChange={(ids) => { scopeInitialized.current = true; setDeploymentIDs(ids.map(Number)); }}
            options={(deployments.data?.items ?? []).map((d) => ({ value: String(d.id), label: d.name }))}
          />
          <span className="text-label text-fg-muted">{t("diagnostics.bundle.deploymentsHint")} <HelpTip content={t("diagnostics.bundle.deploymentsHelp")} /></span>
        </div>
        <div className="flex flex-col gap-1.5">
          <span className="text-body">{t("diagnostics.bundle.nodes")}</span>
          <MultiSelect
            aria-label={t("diagnostics.bundle.nodes")}
            className="max-h-24 overflow-y-auto"
            value={nodeUUIDs}
            onChange={(ids) => { scopeInitialized.current = true; setNodeUUIDs(ids); }}
            options={(nodes.data?.items ?? []).map((n) => ({ value: n.uuid, label: nodeDisplayName(n) }))}
          />
          <span className="text-label text-fg-muted">{t("diagnostics.bundle.nodesHelp", { max: limits?.max_nodes ?? 64 })}</span>
        </div>
        {(hasSuggested || !scopeEmpty) && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-label text-fg-muted">
              {usingSuggested && suggested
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
