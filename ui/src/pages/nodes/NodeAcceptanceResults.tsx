import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { CheckStatusBadge, worstCheckStatus } from "../../checkStatus";
import DetailSection from "../../components/detail/DetailSection";
import EmptyState from "../../components/EmptyState";
import { Button } from "../../components/ui/button";
import { productMessageText } from "../../apiError";
import { formatTime } from "../../i18n/datetime";
import { nodeOccupantsApi, type GpuJobResult, type JobCheck } from "../../nodeOccupantsApi";
import { localizedLabel } from "../../tasksApi";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";

/** The reason of a check that did not pass, only when the console has words for its code. */
function reason(tc: (key: string, options: Record<string, unknown>) => string, check: JobCheck): string {
  if (!check.code || check.status === "pass") return "";
  const text = productMessageText(tc, { code: check.code, params: check.params, message: "" });
  return text === check.code ? "" : text;
}

function CheckLine({ check }: { check: JobCheck }) {
  const { i18n } = useTranslation("nodes");
  const { t: tc } = useTranslation("common");
  const why = reason(tc as never, check);
  const metrics = (check.metrics ?? []).map((metric) => `${metric.name} ${metric.value}${metric.unit ? ` ${metric.unit}` : ""}`).join(" · ");
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <CheckStatusBadge status={check.status} />
      <span className="font-medium">{localizedLabel(check.title, i18n.language) || check.id}</span>
      {metrics && <span className="text-fg-muted">{metrics}</span>}
      {why && <span className="text-fg-muted">{why}</span>}
    </li>
  );
}

/** One card: its overall status, the run whose checks these are, and each check. */
function CardResult({ card }: { card: GpuJobResult }) {
  const { t } = useTranslation("nodes");
  const checks = card.checks ?? [];
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h6 className="m-0 font-semibold">{t("acceptance.card", { index: card.gpu_index })}</h6>
        {/* The worst of the checks' own statuses, drawn as is: the card is not judged here. */}
        {checks.length > 0 && <CheckStatusBadge status={worstCheckStatus(checks.map((check) => check.status))} />}
        <Link to={`/tasks/job-runs/${encodeURIComponent(card.run_id)}`} title={t("acceptance.run")}>{card.app} / {card.job}</Link>
        <span className="text-fg-muted">{card.instance_name}</span>
        <span className="text-label text-fg-subtle">{formatTime(card.recorded_at)}</span>
      </div>
      <ul className="m-0 flex list-none flex-col gap-1.5 p-0">{checks.map((check, index) => <CheckLine key={`${index}/${check.id}`} check={check} />)}</ul>
    </div>
  );
}

/**
 * NodeAcceptanceResults is the latest checks of the node's cards, from the job
 * runs that reported them, whichever app they belong to. Its states are the
 * ones of any read: loading, the server's error (a node that does not exist
 * is a 404 like any other), nothing recorded yet, and the cards.
 */
export default function NodeAcceptanceResults({ nodeUUID }: { nodeUUID: string }) {
  const { t } = useTranslation("nodes");
  const [state, setState] = useState<{ cards: GpuJobResult[] } | { error: Error } | null>(null);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setState(null);
    nodeOccupantsApi.jobResults(nodeUUID, controller.signal).then(
      (results) => { if (!controller.signal.aborted) setState({ cards: results.gpus ?? [] }); },
      (cause: unknown) => { if (!controller.signal.aborted) setState({ error: cause instanceof Error ? cause : new Error(String(cause)) }); },
    );
    return () => controller.abort();
  }, [nodeUUID, attempt]);
  return (
    <DetailSection title={t("acceptance.title")}>
      {!state ? <Spinner label={t("acceptance.loading")} /> : "error" in state ? (
        <Notice tone="danger" role="alert" title={t("acceptance.loadFailed")} action={<Button variant="secondary" onClick={() => setAttempt((n) => n + 1)}>{t("acceptance.retry")}</Button>}>{state.error.message}</Notice>
      ) : state.cards.length === 0 ? (
        <EmptyState compact description={t("acceptance.empty")} />
      ) : (
        <div className="flex flex-col gap-3">{state.cards.map((card) => <CardResult key={card.gpu_index} card={card} />)}</div>
      )}
    </DetailSection>
  );
}
