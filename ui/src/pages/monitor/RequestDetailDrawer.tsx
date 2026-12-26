import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { traceLinkFor, type MonitorLookupDeployment, type MonitorRequest } from "../../monitorRequestsApi";
import type { MonitorRequestPD } from "../../monitorRequestsApi";
import { callerName, replicaText, RequestDetailLines } from "./RequestRow";
import { formatMS } from "./requestShape";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Facts } from "../../ui-kit/Facts";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { SideDrawer } from "../../ui-kit/SideDrawer";
import CopyableCode from "./CopyableCode";
import { useTraceLink } from "./useTraceLink";

// RequestDetailDrawer shows one request: its request id and trace id (to
// copy, and to open in the tracing backend when a trace link is set), who
// sent it, where it went and the times behind its row. deployment, when
// given, names the deployment and links to its service page, a deleted one
// marked so (a lookup spans deployments; a service page's own list does not
// need it).
export default function RequestDetailDrawer({
  request: r,
  replica,
  deployment,
  onClose,
}: {
  request: MonitorRequest | null;
  replica?: { n: number; node: string };
  deployment?: MonitorLookupDeployment;
  onClose: () => void;
}) {
  const { t } = useTranslation("monitoring");
  const template = useTraceLink(r != null);
  const link = r ? traceLinkFor(template, r.trace_id) : null;
  return (
    <SideDrawer open={r != null} onClose={onClose} title={t("requests.drawer.title")} width={520}>
      {r && (
        <>
          <Facts items={[
            { key: "id", label: t("requests.drawer.requestId"), value: <CopyableCode text={r.id} name={t("requests.drawer.requestId")} /> },
            {
              key: "trace", label: t("requests.drawer.traceId"),
              value: r.trace_id ? (
                <span className="inline-flex flex-wrap items-center gap-2">
                  <CopyableCode text={r.trace_id} name={t("requests.drawer.traceId")} />
                  {link && (
                    <Button asChild size="sm" variant="link" leadingIcon={ConsoleIcon.external}>
                      <a href={link} target="_blank" rel="noopener noreferrer">{t("requests.drawer.openTrace")}</a>
                    </Button>
                  )}
                </span>
              ) : <span className="text-fg-subtle">{t("requests.drawer.noTrace")}</span>,
            },
            ...(deployment !== undefined ? [{
              key: "deployment", label: t("requests.drawer.deployment"),
              value: deployment.name ? (
                <>
                  <Link to={`/monitor/d/${r.deployment_id}`}>{deployment.name}</Link>
                  {deployment.deleted && <Badge size="sm" className="ml-2">{t("requests.drawer.deleted")}</Badge>}
                </>
              ) : t("requests.drawer.deletedDeployment", { id: r.deployment_id }),
            }] : []),
            { key: "caller", label: t("requests.drawer.caller"), value: callerName(r, t) },
            { key: "received", label: t("requests.drawer.received"), value: dayjs(r.received_ms).format("YYYY-MM-DD HH:mm:ss.SSS") },
            { key: "replica", label: r.pd ? t("requests.drawer.decodeReplica") : t("requests.drawer.replica"), value: replicaText(r, replica, t) || "—" },
          ]} />
          {r.pd && <PDSection pd={r.pd} queueMS={r.engine_queue_ms} inStage={r.phase !== "done" && r.dispatch_ms == null} />}
          <Notice
            className="mt-4"
            title={<span className="inline-flex items-center gap-1">{t("requests.drawer.observationTitle")}<HelpTip content={t("requests.drawer.observationScopeHelp")} /></span>}
          >
            <p className="mb-2">{t("requests.drawer.streamingEvidence")}</p>
            <Link to="/settings#diagnostics">{t("requests.drawer.collectEvidence")}</Link>
          </Notice>
          <div className="mt-4">
            <RequestDetailLines r={r} replica="" />
          </div>
        </>
      )}
    </SideDrawer>
  );
}

// PDSection is a PD request's prefill stage: which prefill instance took it,
// how long the gateway waited for it and what that instance said of it, the
// decode instance's wait for the KV, and a fallback when there was one.
function PDSection({ pd, queueMS, inStage }: { pd: MonitorRequestPD; queueMS: number | null; inStage: boolean }) {
  const { t } = useTranslation("monitoring");
  const time = (v: number | null) => (v == null ? "—" : formatMS(v));
  return (
    <Facts className="mt-4" title={t("requests.drawer.pd")} items={[
      { key: "instance", label: t("requests.drawer.pdInstance"), value: pd.prefill_instance_uuid ? <code>{pd.prefill_instance_uuid.slice(0, 8)}</code> : "—" },
      { key: "stage", label: t("requests.drawer.pdStage"), value: inStage ? t("requests.drawer.pdInStage") : time(pd.prefill_ms) },
      { key: "queue", label: t("requests.drawer.pdQueue"), value: time(pd.prefill_queue_ms) },
      { key: "compute", label: t("requests.drawer.pdCompute"), value: time(pd.prefill_compute_ms) },
      { key: "kv", label: t("requests.drawer.pdKV"), value: time(queueMS) },
      ...(pd.fallback ? [{ key: "fallback", label: t("requests.drawer.pdFallback"), value: t(`requests.pdFallback.${pd.fallback}`, { defaultValue: pd.fallback }) }] : []),
    ]} />
  );
}
