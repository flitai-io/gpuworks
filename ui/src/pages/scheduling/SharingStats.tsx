import { useState } from "react";
import { useTranslation } from "react-i18next";
import { usePolling } from "../../api";
import { schedulingApi } from "../../schedulingApi";
import { ScopeHint, SharingTable } from "./TimelineStats";
import WindowPicker from "./WindowPicker";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { Veil } from "../analytics/Loading";
import Panel from "../analytics/Panel";

const SHARING_POLL_MS = 60_000;

/**
 * SharingStats is the stats of the deployments that share cards (every
 * yield policy but never) across the whole fleet: how long each was awake,
 * how often it changed places with others and how long the requests held for
 * its wake waited. The windows are the ones the server lists (its default
 * until one is picked); the figures come from the scheduling activity's
 * rollups, not the event log.
 */
export default function SharingStats() {
  const { t } = useTranslation("scheduling");
  const [picked, setPicked] = useState<string | undefined>(undefined);
  const stats = usePolling(() => schedulingApi.timeline({ sharing: true, window: picked }), SHARING_POLL_MS, [picked]);
  const data = stats.data;
  const picker = data ? <WindowPicker windows={data.windows} value={picked ?? data.window.key} onChange={setPicked} /> : null;
  let body;
  if (!data && stats.error) {
    body = (
      <Notice tone="danger" role="alert" title={t("sharing.loadFailed")} action={<Button variant="tertiary" size="md" onClick={() => void stats.refetch()}>{t("page.retry")}</Button>}>{stats.error.message}</Notice>
    );
  } else if (!data) {
    body = <div className="scheduling-loading"><Spinner label={t("sharing.loading")} /></div>;
  } else {
    body = (
      <Veil loading={stats.loading}>
        {stats.error && (
          <Notice tone="warning" role="alert" className="mb-3" title={t("sharing.refreshFailed", { detail: stats.error.message })} action={<Button variant="tertiary" size="sm" onClick={() => void stats.refetch()}>{t("page.retry")}</Button>} />
        )}
        <SharingTable rows={data.deployments} />
      </Veil>
    );
  }
  const title = <>{t("sharing.title")}<ScopeHint scope={data?.scope} /></>;
  return <Panel className="scheduling-card scheduling-sharing-card" title={title} extra={picker} flush={Boolean(data)}>{body}</Panel>;
}
