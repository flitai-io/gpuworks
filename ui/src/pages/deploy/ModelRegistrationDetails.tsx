import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { ModelCore, ModelPresenceSummary } from "../../api";

/** Where a registration's files are ready. A model read by ID has no presence summary. */
export function modelLocation(t: TFunction<"deploy">, presence?: ModelPresenceSummary) {
  if (!presence) return t("weightSourceModal.locationUnknown");
  const parts: string[] = [];
  if (presence.ready_nodes > 0) parts.push(t("weightSourceModal.onNodes", { count: presence.ready_nodes }));
  if (presence.ready_storages > 0) parts.push(t("weightSourceModal.onStorages", { count: presence.ready_storages }));
  return parts.length ? parts.join(" · ") : t("weightSourceModal.noFiles");
}

/** List summaries identify ready locations, not their storage backend or name. */
export default function ModelRegistrationDetails({ model }: {
  model: ModelCore & { presence?: ModelPresenceSummary };
}) {
  const { t } = useTranslation("deploy");
  const location = modelLocation(t, model.presence);
  return <span className="inline-flex items-center flex-wrap gap-[6px]">
    <span title={model.revision || undefined} className="text-fg-muted">{model.revision ? t("weightSourceModal.revision", { revision: model.revision }) : t("weightSourceModal.revisionUnknown")}</span>
    <span className="text-fg-muted">{location}</span>
  </span>;
}
