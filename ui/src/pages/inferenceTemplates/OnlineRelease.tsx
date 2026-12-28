import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api, type CommunityCatalogItem, type CommunityCopy, type CommunityResolvedDetail, type CommunityRelease, type CommunityReview } from "../../api";
import { APIError } from "../../apiError";
import { useSessionUser } from "../../components/sessionUser";
import { Button } from "../../components/ui/button";
import { Confirmation } from "./CommunityConfirmation";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { ResourceCheckNotes, ResourceChecks } from "./ClusterFit";
import { ReleaseContent } from "./ReleaseContent";
import { ReleaseRuntime, ReleaseInstructions } from "./ReleaseFacts";
import { LocalRelease } from "./LocalRelease";
import { copiesPath, releaseQuery, samePlan, sameRelease, sameSignedPlan, validResolution } from "./communityLinks";

type Selection = { release: CommunityRelease; expected?: CommunityCatalogItem; setSaving?: (value: boolean) => void };

function sameReview(detail: CommunityResolvedDetail, review: CommunityReview) {
  if (review.resolution && review.resolution !== (detail.resolution_source ?? "catalog")) return false;
  if (detail.resolution_source === "release" && (review.resolution !== "release" || review.can_deploy || !review.blockers?.includes("REQUIREMENT_UNKNOWN") ||
    !review.last_verified_at || !Number.isFinite(Date.parse(review.last_verified_at)))) return false;
  return !!review.preview_token && !review.revocations_stale && Number.isFinite(Date.parse(review.expires_at)) &&
    (!detail.yaml || !review.yaml || detail.yaml === review.yaml) && samePlan(detail, review) && detail.format === review.format && detail.image === review.image && detail.weights === review.weights &&
    (detail.local?.release_id ?? null) === review.expected_local_release_id &&
    (detail.local ? review.etag === '"' + detail.local.revision + '"' : !review.etag) &&
    JSON.stringify(detail.risks) === JSON.stringify(review.risks) &&
    JSON.stringify(detail.files) === JSON.stringify(review.files) && JSON.stringify(detail.diff) === JSON.stringify(review.diff);
}

// The catalog page and a public handoff share this boundary. Never carry
// requests, review tickets or acknowledgments across sessions or selections.
export function OnlineRelease({ release, expected, setSaving }: Selection) {
  const user = useSessionUser();
  const { i18n } = useTranslation("inferenceTemplates");
  const key = [i18n.language, user?.tenant?.id, user?.id, user?.role, releaseQuery(release), expected?.manifest_sha].join("|");
  return <ReleaseSession key={key} release={release} expected={expected} setSaving={setSaving} admin={user?.role === "admin"} />;
}

function ReleaseSession({ release, expected, admin, setSaving }: Selection & { admin: boolean }) {
  const { t } = useTranslation("inferenceTemplates");
  const { hub, plan_id, release_id } = release;
  const [session, setSession] = useState<{ request: number; detail: CommunityResolvedDetail; review?: CommunityReview }>();
  const [error, setError] = useState<string>();
  const [retry, setRetry] = useState(0);
  const sectionState = useState("overview");
  const [copy, setCopy] = useState<CommunityCopy>();
  const navigate = useNavigate();
  const failureMessage = useCallback((reason: unknown) => {
    if (reason instanceof APIError) {
      if (reason.status === 503) return t("releaseReview.unreachable");
      if (reason.code === "COMMUNITY_UNTRUSTED") return t("releaseReview.untrusted");
      if (reason.code === "COMMUNITY_RELEASE_CONFLICT") return t("releaseReview.changed");
      return reason.message;
    }
    return t("catalog.detailsFailed");
  }, [t]);

  useEffect(() => {
    const controller = new AbortController();
    const ref = { hub, plan_id, release_id };
    async function read() {
      const copies = await api.community.copies(controller.signal).catch(() => undefined);
      if (controller.signal.aborted) return;
      const installed = copies?.items.find(c => sameRelease(ref, c));
      if (installed && (!expected || (sameSignedPlan(installed, expected) &&
        (!expected.local || (expected.local.copy_id === installed.copy_id && expected.local.revision === installed.revision))))) {
        setCopy(installed);
        return;
      }
      const result = await api.community.detail(ref, controller.signal);
      if (controller.signal.aborted) return;
      if (!validResolution(result) || !sameRelease(ref, result) || (expected && !samePlan(expected, result))) {
        setError(t("catalog.detailsFailed"));
        return;
      }
      // Give each preview request a fresh form before the ticket arrives.
      // Filling in that ticket must not remount the comparison or reload its index.
      setSession(previous => ({ request: (previous?.request ?? 0) + 1, detail: result }));
      if (!admin) return;
      if (result.install_state === "imported" && result.local) {
        const rows = await api.community.original(result.local.copy_id, controller.signal);
        if (controller.signal.aborted) return;
        const local = rows.items.find(c => sameSignedPlan(c, result) &&
          c.copy_id === result.local?.copy_id && c.revision === result.local.revision);
        if (local) setCopy(local);
        else setError(t("releaseReview.changed"));
        return;
      }
      const preview = await api.community.preview(ref, controller.signal);
      if (controller.signal.aborted) return;
      if (!sameReview(result, preview)) setError(t("releaseReview.changed"));
      else setSession(current => current?.detail === result ? {
        ...current, review: { ...preview, resolution: preview.resolution ?? result.resolution_source },
      } : current);
    }
    void read().catch(reason => { if (!controller.signal.aborted) setError(failureMessage(reason)); });
    return () => controller.abort();
  }, [hub, plan_id, release_id, expected, admin, retry, t, failureMessage]);

  const local = admin && <Link className="text-fg-brand hover:underline" state={{ localFile: true }}
    to={"/community/import?" + releaseQuery(release)}>{t("market.local")}</Link>;
  function reloadDetail() {
    setSession(undefined);
    setCopy(undefined);
    setError(undefined);
    setRetry(value => value + 1);
  }

  if (error) return <div className="grid gap-4">
    <Notice role="alert" tone="danger" title={error} action={<Button variant="secondary" onClick={reloadDetail}>{t("flat.retry")}</Button>} />
    <div className="flex flex-wrap gap-4">
      <Link className="text-fg-brand hover:underline" to="/inference-templates?view=market">{t("views.market")}</Link>
      {local}
    </div>
  </div>;
  if (copy) return <LocalRelease copy={copy} record={!!expected} setSaving={setSaving} onStale={reloadDetail} onRemove={() => navigate(copiesPath,{ replace: true })} />;
  if (!session) return <Spinner label={t("flow.loading")} />;
  const { detail, review, request } = session;
  const record = expected ? { detail, sectionState } : undefined;
  const details = <>
    {detail.resolution_source === "release" && <Notice title={t("releaseReview.verified")} />}
    {!expected && <>
      <section className="grid min-w-0 gap-3">
        <h2 className="text-base font-semibold">{t("releaseReview.configuration")}</h2>
        <ReleaseRuntime detail={detail} />
      </section>
      <ReleaseInstructions detail={detail} />
      <section className="grid min-w-0 gap-3">
        <ResourceChecks detail={detail} />
        <ResourceCheckNotes detail={detail} />
      </section>
    </>}
    {local}
  </>;
  return admin ? <Confirmation record={record} key={request} review={review} detail={detail} setSaving={setSaving}
    recheck={reloadDetail}>{details}</Confirmation> :
    <ReleaseContent record={record} plan={detail} actions={<Notice title={t("market.permissions")} />}>
      {details}
    </ReleaseContent>;
}
