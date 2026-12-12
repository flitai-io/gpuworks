import { useTranslation } from "react-i18next";

import type { RoutingObservation } from "../../api";
import { formatTime } from "../../i18n/datetime";
import { replicaName, routingEventText } from "./routingText";

/** The newest routing events of a deployment, newest first. */
export default function RoutingEventList({ observation }: { observation: RoutingObservation }) {
  const { t } = useTranslation("routing");
  if (observation.events.length === 0) return <p className="m-0 text-body text-fg-muted">{t("events.empty")}</p>;
  const names = new Map(observation.replicas.map((r) => [r.instance_uuid, replicaName(r)]));
  return (
    <ol className="m-0 flex list-none flex-col gap-2 p-0" aria-label={t("events.title")}>
      {observation.events.map((e, i) => (
        <li key={`${e.time_ms}-${i}`} className="flex flex-wrap gap-x-3 gap-y-0.5 text-body">
          <time className="shrink-0 text-fg-muted tabular-nums" dateTime={new Date(e.time_ms).toISOString()}>{formatTime(e.time_ms)}</time>
          <span>{routingEventText(t, e, names.get(e.instance_uuid) ?? e.instance_uuid.slice(0, 8))}</span>
        </li>
      ))}
    </ol>
  );
}
