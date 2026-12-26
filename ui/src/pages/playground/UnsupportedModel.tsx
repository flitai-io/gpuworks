import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Notice } from "../../ui-kit/Notice";
import { playgroundRoute } from "./route";
import type { PlaygroundModel } from "./types";

export default function UnsupportedModel({ modelID, models }: { modelID: string; models: PlaygroundModel[] }) {
  const { t } = useTranslation("playground");
  const model = models.find((item) => item.id === modelID);
  if (!model) {
    return (
      <Notice tone="warning" title={t("page.unavailableModel", { model: modelID })}>
        {t("page.unavailableHint")}
      </Notice>
    );
  }
  return (
    <Notice tone="warning" title={t("page.unsupportedModel", { model: modelID })}>
      <div className="flex flex-wrap items-center gap-2">
        {model.operations.map((operation) => (
          <Link key={operation.type} className="text-fg-brand underline underline-offset-2" to={playgroundRoute(operation, modelID)}>
            {operation.type}
          </Link>
        ))}
      </div>
    </Notice>
  );
}
