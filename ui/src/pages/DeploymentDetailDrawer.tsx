import { useCallback, useEffect, useRef, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";

import { api, useEventPayload, useEvents, type Deployment, type DeploymentListItem, type RoutingPolicyOption } from "../api";
import { apiErrorText } from "../apiError";
import { useAssistantSubjects } from "../assistant/AssistantContext";
import { deploymentSubjects } from "../assistant/pageSubjects";
import DeploymentMetricsPanel from "../components/DeploymentMetricsPanel";
import { MetricWindowProvider } from "../components/MetricWindow";
import DetailDrawer from "../components/detail/DetailDrawer";
import { Button } from "../components/ui/button";
import { Checkbox } from "../components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "../components/ui/dialog";
import { Skeleton } from "../components/ui/skeleton";
import { isModelFileReady } from "../storageTypes";
import { Notice } from "../ui-kit/Notice";
import { TabItem, TabPanel, Tabs, TabsList } from "../ui-kit/Tabs";
import { message } from "../ui-kit/feedback";
import DeploymentDetailOverview from "./DeploymentDetailOverview";
import DeploymentInstances from "./DeploymentInstances";
import DeploymentDetailActions, { type DeploymentActions } from "./DeploymentLifecycleActions";
import { createRefreshCoalescer } from "./evaluations/evaluationRefresh";

const DETAIL_REFRESH_MS = 15_000;

export function DeleteDeploymentDialog({ dep, onClose, onDeleted, trigger }: {
  dep: Pick<Deployment, "id" | "name">;
  onClose?: () => void;
  onDeleted: (id: number) => void;
  trigger?: ReactElement;
}) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const [open, setOpen] = useState(!trigger);
  const [force, setForce] = useState(false);
  const [deleting, setDeleting] = useState(false);

  function close() {
    setForce(false);
    setOpen(false);
    onClose?.();
  }

  async function remove() {
    if (deleting) return;
    setDeleting(true);
    try {
      await api.deleteDeployment(dep.id, force);
      message.success(force ? t("delete.forced") : t("delete.started"));
      close();
      onDeleted(dep.id);
    } catch (e) {
      message.error(t("delete.failed", { detail: apiErrorText(tCommon, e) }));
    } finally {
      setDeleting(false);
    }
  }

  return <Dialog open={open} disablePointerDismissal={deleting} onOpenChange={(next, event) => {
    if (next) setOpen(true);
    else if (deleting) event.cancel();
    else close();
  }}>
    {trigger && <DialogTrigger render={trigger} />}
    <DialogContent size="lg" className="flex flex-col" nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={deleting}>
      <form className="flex min-h-0 flex-col" onSubmit={event => { event.preventDefault(); void remove(); }}>
        <DialogHeader><DialogTitle>{t("delete.title", { name: dep.name })}</DialogTitle></DialogHeader>
        <div className="flex min-h-0 flex-col gap-3 overflow-y-auto">
          <DialogDescription>{t("delete.description")}</DialogDescription>
          <label className="flex items-center gap-2">
            <Checkbox checked={force} onCheckedChange={setForce} disabled={deleting} />
            {t("delete.force")}
          </label>
          {force && <Notice tone="warning" title={t("delete.forceWarning")}>{t("delete.forceDescription")}</Notice>}
        </div>
        <DialogFooter>
          <Button type="button" variant="tertiary" disabled={deleting} onClick={close}>{t("delete.cancel")}</Button>
          <Button type="submit" variant="destructive" loading={deleting}>{t(force ? "delete.forceButton" : "delete.button")}</Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>;
}

export default function DeploymentDetail({
  id,
  routingPolicies,
  routingOptions,
  focusInstance,
  onClose,
  onDeleted,
  actionsFor,
}: {
  id: number | null;
  focusInstance?: string | null;
  routingPolicies: RoutingPolicyOption[];
  routingOptions: Array<{ value: RoutingPolicyOption["value"]; label: string }>;
  onClose: () => void;
  onDeleted: (id: number) => void;
  actionsFor: (dep: DeploymentListItem) => DeploymentActions;
}) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const [loaded, setLoaded] = useState<Deployment | null>(null);
  const firstTab = !focusInstance ? "overview" : "instances";
  const [detailTab, setDetailTab] = useState(firstTab);
  const [visitedInstances, setVisitedInstances] = useState<number | null>(null);
  useEffect(() => {
    if (detailTab === "instances") setVisitedInstances(id);
  }, [detailTab, id]);
  const [drilldown, setDrilldown] = useState<{ uuid: string; visit: number; target: "metrics" | "startup" } | null>(null);
  useEffect(() => {
    setDetailTab(firstTab);
    setDrilldown(null);
  }, [id, focusInstance, firstTab]);
  const inspectInstance = (uuid: string) => {
    setDrilldown((last) => ({ uuid, visit: (last?.visit ?? 0) + 1, target: "metrics" }));
    setDetailTab("instances");
  };
  const [loadError, setLoadError] = useState<Error | null>(null);
  const { t: tAI } = useTranslation("ai");
  const dep = loaded?.id === id ? loaded : null;
  const seenLaunches = useRef(new Set<number>());
  useEffect(() => {
    if (!dep || seenLaunches.current.has(dep.id)) return;
    const instances = dep.instances ?? [];
    if (focusInstance || drilldown || instances.some(inst => ["running", "failed", "stopped", "removing"].includes(inst.state))) {
      seenLaunches.current.add(dep.id);
      return;
    }
    const first = [...instances].reverse().find(inst => inst.replica && inst.dist_role !== "follower");
    if (!first || !["pulling", "starting", "optimizing"].includes(first.state)) return;
    if (dep.model_progress?.some(row => row.node_uuid === first.node_uuid && !isModelFileReady(row.state))) return;
    seenLaunches.current.add(dep.id);
    setDrilldown(last => ({ uuid: first.uuid, visit: (last?.visit ?? 0) + 1, target: "startup" }));
    setDetailTab("instances");
  }, [dep, drilldown, focusInstance]);
  useAssistantSubjects(dep ? deploymentSubjects(dep, tAI) : null);
  const requestVersion = useRef(0);
  const currentIDRef = useRef(id);
  currentIDRef.current = id;

  const load = useCallback(async () => {
    if (id == null) return;
    const version = ++requestVersion.current;
    try {
      const next = await api.deployment(id);
      if (currentIDRef.current === id && version === requestVersion.current) {
        setLoaded(next);
        setLoadError(null);
      }
    } catch (error) {
      if (currentIDRef.current === id && version === requestVersion.current) setLoadError(error instanceof Error ? error : new Error(String(error)));
    }
  }, [id]);
  const refreshRef = useRef<ReturnType<typeof createRefreshCoalescer> | null>(null);
  const refresh = useCallback(() => refreshRef.current?.trigger(), []);
  useEffect(() => {
    setLoaded(null);
    setLoadError(null);
    if (id == null) return;
    const coalescer = createRefreshCoalescer(load, 1000);
    refreshRef.current = coalescer;
    coalescer.trigger();
    const refreshVisible = () => { if (!document.hidden) coalescer.trigger(); };
    const interval = setInterval(refreshVisible, DETAIL_REFRESH_MS);
    document.addEventListener("visibilitychange", refreshVisible);
    return () => {
      clearInterval(interval);
      document.removeEventListener("visibilitychange", refreshVisible);
      refreshRef.current = null;
      coalescer.dispose();
    };
  }, [id, load]);
  useEvents("instance", refresh);
  useEvents("deployment", refresh);
  useEvents("modelfile", refresh);
  useEventPayload("node", (event) => { if (event.reason?.startsWith("state:")) refresh(); });
  const instanceCount = dep?.instances?.length ?? 0;
  const instanceDetailsLabel = instanceCount ? t("detail.instances", { count: instanceCount }) : t("detail.instanceDetails");

  return (
    <DetailDrawer
      width="min(832px, calc(100vw - 32px))"
      title={dep?.name || t("detail.title")}
      className="deployment-detail-drawer"
      open={id != null}
      onClose={onClose}
      extra={dep && (
        <DeploymentDetailActions key={dep.id} dep={dep} actions={actionsFor(dep)} onChanged={load}
          deleteButton={<DeleteDeploymentDialog dep={dep} onDeleted={onDeleted}
            trigger={<Button variant="tertiary" size="sm" className="text-fg-danger">{t("delete.button")}</Button>} />} />
      )}
    >
      {loadError && (
        <Notice
          tone="danger"
          title={tCommon("dataTable.loadFailed")}
          action={<Button type="button" variant="secondary" size="sm" onClick={refresh}>{tCommon("actions.retry")}</Button>}
        >
          {apiErrorText(tCommon, loadError)}
        </Notice>
      )}
      {!dep && !loadError && <Skeleton className="h-20 w-full" />}
      {dep && (
        <div className="deployment-detail-content">
          <MetricWindowProvider key={dep.id}>
            <Tabs className="deployment-inspection-tabs deployment-detail-tabs" value={detailTab} onValueChange={setDetailTab} variant="underline">
              <TabsList className="deployment-top-tabs m-0 max-w-full" aria-label={t("detail.title")}>
                <TabItem value="overview" label={t("detail.title")} />
                <TabItem value="instances" label={instanceDetailsLabel} />
              </TabsList>
              <TabPanel value="overview" className="pt-3">
                <DeploymentDetailOverview dep={dep} onChanged={load} routingPolicies={routingPolicies} routingOptions={routingOptions} />
                <section className="deployment-metrics-section" aria-label={t("detail.metrics")}>
                  <h4 className="deployment-section-title">{t("detail.metrics")}</h4>
                  <DeploymentMetricsPanel instances={dep.instances ?? []} deploymentId={dep.id} onSelectInstance={inspectInstance} />
                </section>
              </TabPanel>
              <TabPanel value="instances" keepMounted={visitedInstances === dep.id}>
                <DeploymentInstances key={`${dep.id}:${focusInstance ?? ""}:${drilldown?.visit ?? 0}`}
                  dep={dep} focus={drilldown?.uuid ?? focusInstance} focusStartup={drilldown?.target === "startup"} initialView={drilldown?.target === "metrics" ? "metrics" : undefined} onChanged={load} />
              </TabPanel>
            </Tabs>
          </MetricWindowProvider>
        </div>
      )}
    </DetailDrawer>
  );
}
