import { useState } from "react";
import { useTranslation } from "react-i18next";

import { api, type DeploymentRouting, type RoutingReplica } from "../../api";
import { usePolling } from "../../api/polling";
import { apiErrorText } from "../../apiError";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { Skeleton } from "../../components/ui/skeleton";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import DeploymentRoutingRulesDialog from "./DeploymentRoutingRulesDialog";
import ReplicaRoutingDialog from "./ReplicaRoutingDialog";
import RoutingEventList from "./RoutingEventList";
import RoutingShareChart from "./RoutingShareChart";
import { replicaName, routingStateDetail, routingStateLabel, routingStateTone, routingStateWhy } from "./routingText";

const routingRefreshMs = 5000;

/**
 * The deployment drawer's Routing tab: the rules in force and where each
 * comes from, what the gateway does with each replica, each replica's share
 * over the last hour and the routing events. Everything is the server's
 * (GET /deployments/{id}/routing); the replica control and the rules dialog
 * write through their own routes.
 */
export default function DeploymentRoutingTab({ deploymentId, name, focus }: { deploymentId: number; name: string; focus?: string | null }) {
  const { t } = useTranslation("routing");
  const { t: tCommon } = useTranslation("common");
  const { data, error, loading, refresh } = usePolling(() => api.deploymentRouting(deploymentId), routingRefreshMs, [deploymentId]);
  const [controlling, setControlling] = useState<RoutingReplica | null>(null);
  const [editing, setEditing] = useState(false);
  if (error && !data) {
    return <Notice tone="danger" title={t("loadFailed", { detail: apiErrorText(tCommon, error) })} action={<Button size="sm" variant="secondary" onClick={() => void refresh()}>{tCommon("actions.retry")}</Button>} />;
  }
  if (loading && !data) return <Skeleton className="h-40 w-full" />;
  if (!data?.applicable) return null;
  const observation = data.observation;
  return (
    <div className="flex flex-col gap-5 pt-3">
      <RulesInForce routing={data} onEdit={() => setEditing(true)} />
      {observation && (
        <section className="flex flex-col gap-2" aria-label={t("columns.state")}>
          <ReplicaTable routing={data} focus={focus} onControl={setControlling} />
        </section>
      )}
      {observation && (
        <section className="flex flex-col gap-2" aria-label={t("share.title")}>
          <h4 className="m-0 inline-flex items-center gap-1 text-body font-semibold">{t("share.title")}<HelpTip content={t("share.help")} label={t("share.title")} /></h4>
          <RoutingShareChart observation={observation} height={180} />
        </section>
      )}
      {observation && (
        <section className="flex flex-col gap-2" aria-label={t("events.title")}>
          <h4 className="m-0 text-body font-semibold">{t("events.title")}</h4>
          <RoutingEventList observation={observation} />
        </section>
      )}
      <ReplicaRoutingDialog replica={controlling} dictionary={data.dictionary} onClose={() => setControlling(null)} onSaved={() => void refresh()} />
      <DeploymentRoutingRulesDialog open={editing} deploymentId={deploymentId} name={name} routing={data} onClose={() => setEditing(false)} onSaved={() => void refresh()} />
    </div>
  );
}

function RulesInForce({ routing, onEdit }: { routing: DeploymentRouting; onEdit: () => void }) {
  const { t } = useTranslation("routing");
  const rules = routing.rules;
  if (!rules) return null;
  const ss = rules.slow_start;
  const sr = rules.slow_replica;
  const chips: { name: string; value: string; source: string }[] = [
    { name: t("rules.cost"), value: t("rules.costValue"), source: t("rules.builtin") },
    { name: t("rules.slowStart"), value: ss.enabled ? t("rules.slowStartValue", { window: ss.window_seconds, initial: ss.initial_concurrency }) : t("rules.off"), source: t(`rules.source.${rules.slow_start_source}`) },
    {
      name: t("rules.slowReplica"),
      value: sr.enabled ? t("rules.slowReplicaValue", { preset: t(`preset.${sr.preset}`), threshold: sr.threshold, keep: sr.keep_percent }) : t("rules.off"),
      source: t(`rules.source.${rules.slow_replica_source}`),
    },
    { name: t("rules.kv"), value: t("rules.kvValue"), source: t("rules.builtin") },
  ];
  return (
    <section className="flex flex-col gap-2" aria-label={t("rules.title")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="m-0 text-body font-semibold">{t("rules.title")}</h4>
        <Button size="sm" variant="secondary" onClick={onEdit}>{t("rules.edit")}</Button>
      </div>
      <ul className="m-0 flex list-none flex-wrap gap-2 p-0">
        {chips.map((c) => (
          <li key={c.name} className="inline-flex items-center gap-2 rounded-md border border-border-subtle px-2 py-1 text-body">
            <span className="font-medium">{c.name}</span>
            <span className="text-fg-muted">{c.value}</span>
            <Badge size="sm" variant="plain">{c.source}</Badge>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ReplicaTable({ routing, focus, onControl }: { routing: DeploymentRouting; focus?: string | null; onControl: (r: RoutingReplica) => void }) {
  const { t } = useTranslation("routing");
  const replicas = routing.observation?.replicas ?? [];
  const recovery = routing.dictionary?.recovery_seconds ?? 0;
  return (
    <Table aria-label={t("tab")}>
      <TableHeader>
        <TableRow>
          <TableHead>{t("columns.replica")}</TableHead>
          <TableHead>{t("columns.state")}</TableHead>
          <TableHead><span className="inline-flex items-center gap-1">{t("columns.share")}<HelpTip content={t("shareHelp")} label={t("columns.share")} /></span></TableHead>
          <TableHead>{t("columns.inflight")}</TableHead>
          <TableHead>{t("columns.ttft")}</TableHead>
          <TableHead>{t("columns.actions")}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {replicas.map((r) => {
          const label = routingStateLabel(t, r);
          return (
            <TableRow key={r.instance_uuid} data-instance={r.instance_uuid} data-focused={focus === r.instance_uuid || undefined}>
              <TableCell>
                <span className="flex flex-col">
                  <span className="font-medium">{replicaName(r)}</span>
                  {r.gpu_indexes.length > 0 && <span className="text-fg-muted">GPU {r.gpu_indexes.join(",")}</span>}
                </span>
              </TableCell>
              <TableCell>
                <span className="flex flex-col items-start gap-0.5">
                  <span className="inline-flex items-center gap-1">
                    <Badge size="sm" status={routingStateTone[r.state]}>{label}</Badge>
                    <HelpTip content={routingStateWhy(t, r, routing.rules, recovery)} label={t("why.title", { state: label })} />
                  </span>
                  <span className="text-fg-muted">{routingStateDetail(t, r)}</span>
                </span>
              </TableCell>
              <TableCell className="tabular-nums">{r.share_pct == null ? "—" : `${r.share_pct}%`}</TableCell>
              <TableCell className="tabular-nums">{t("inflightOf", { inflight: r.inflight, cap: r.cap > 0 ? r.cap : (r.run_slots > 0 ? r.run_slots : t("noCap")) })}</TableCell>
              <TableCell className={r.state === "slow" ? "tabular-nums text-fg-warning" : "tabular-nums"}>{r.ttft_ms == null ? "—" : `${r.ttft_ms} ms`}</TableCell>
              <TableCell>
                <Button size="sm" variant="secondary" onClick={() => onControl(r)}>
                  {r.control.mode === "pause" ? t("control.resume") : t("control.action")}
                </Button>
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}
