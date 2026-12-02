import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { CheckStatusBadge } from "../../checkStatus";
import DetailSection from "../../components/detail/DetailSection";
import { productMessageText } from "../../apiError";
import { formatTime } from "../../i18n/datetime";
import { nodeOccupantsApi, type GpuJobResults, type JobCheck } from "../../nodeOccupantsApi";
import { localizedLabel } from "../../tasksApi";

/** The reason of a check that did not pass, only when the console has words for its code. */
function reason(tc: (key: string, options: Record<string, unknown>) => string, check: JobCheck): string {
  if (!check.code || check.status === "pass") return "";
  const text = productMessageText(tc, { code: check.code, params: check.params, message: "" });
  return text === check.code ? "" : text;
}

function CheckLine({ check }: { check: JobCheck }) {
  const { t, i18n } = useTranslation("nodes");
  const { t: tc } = useTranslation("common");
  const why = reason(tc as never, check);
  const metrics = (check.metrics ?? []).map((metric) => `${metric.name} ${metric.value}${metric.unit ? ` ${metric.unit}` : ""}`).join(" · ");
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <CheckStatusBadge status={check.status} />
      <span className="font-medium">{localizedLabel(check.title, i18n.language) || check.id}</span>
      {metrics && <span className="text-fg-muted">{metrics}</span>}
      {why && <span className="text-fg-muted">{why}</span>}
      {check.at && <span className="text-label text-fg-subtle">{formatTime(check.at)}</span>}
      {check.run_id && <Link to={`/tasks/job-runs/${encodeURIComponent(check.run_id)}`}>{t("acceptance.run")}</Link>}
    </li>
  );
}

/**
 * NodeAcceptanceResults is the latest acceptance checks of the node's cards,
 * from the job runs that ran on them. It is shown only when there is
 * something to show: a server without the route, an unreadable answer and a
 * node nothing has run on all leave the tab as it was.
 */
export default function NodeAcceptanceResults({ nodeUUID }: { nodeUUID: string }) {
  const { t } = useTranslation("nodes");
  const [cards, setCards] = useState<GpuJobResults[]>([]);
  useEffect(() => {
    let alive = true;
    setCards([]);
    nodeOccupantsApi.jobResults(nodeUUID)
      .then((results) => { if (alive) setCards((results?.items ?? []).filter((card) => (card.checks ?? []).length > 0)); })
      .catch(() => { /* the section is an extra: without it the tab is complete */ });
    return () => { alive = false; };
  }, [nodeUUID]);
  if (cards.length === 0) return null;
  return (
    <DetailSection title={t("acceptance.title")}>
      <div className="flex flex-col gap-3">
        {cards.map((card) => (
          <div key={card.gpu_index} className="flex flex-col gap-1.5">
            <h6 className="font-semibold">{t("acceptance.card", { index: card.gpu_index })}</h6>
            <ul className="m-0 flex list-none flex-col gap-1.5 p-0">{card.checks.map((check) => <CheckLine key={`${check.id}/${check.run_id ?? ""}`} check={check} />)}</ul>
          </div>
        ))}
      </div>
    </DetailSection>
  );
}
