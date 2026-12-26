import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import CopyButton from "../../components/CopyButton";
import { useDeployFormInstance, useDeployWatch } from "../../ui-kit/form/DeployForm";
import { useTranslation } from "react-i18next";
import { specDisplayName } from "../inferenceTemplateFlat";
import type { WeightModel } from "./useTemplateWeightSource";
import { ModelSourceTag } from "../ModelsPageParts";
import type { TemplateSpecSelection } from "./deployHelpers";

export default function DeployTemplateBar({
  selection,
  changed,
  evaluatedImage,
  onDetails,
  weightModel,
}: {
  selection: TemplateSpecSelection;
  changed?: boolean;
  evaluatedImage?: string;
  onDetails: () => void;
  /** The registered model that now provides the weights, once chosen. */
  weightModel?: WeightModel;
}) {
  const { t, i18n } = useTranslation("deploy");
  const form = useDeployFormInstance();
  const imageOverride = useDeployWatch("image", { form, preserve: true }) as
    string | undefined;
  const spec = selection.spec;
  const currentImage =
    imageOverride ||
    evaluatedImage ||
    spec.image ||
    t("templateLock.imagePending");
  return (
    <section className="deploy-template-lockbar">
      <div>
        <strong>
          {spec.weight_sources[0]?.repo_id}
        </strong>
        <span className={changed === undefined ? "text-fg-muted" : changed ? "text-fg-warning" : "text-fg-success"}>
          {changed === undefined
            ? t("catalog.evaluationPending")
            : changed
              ? t("templateLock.deviated")
              : t("templateLock.usingPreset")}
        </span>
      </div>
      {weightModel && (
        <span>
          {t("templateLock.weightSource")}: <ModelSourceTag source={weightModel.source} />
          {weightModel.source_id}
        </span>
      )}
      <Badge color="purple" size="sm">
        {spec.quantization} ·{" "}
        {spec.weight_bytes
          ? `${(spec.weight_bytes / 1024 ** 3).toFixed(1)} GiB`
          : t("templateLock.sizePending")}
      </Badge>
      <Badge status="danger" size="sm">{specDisplayName(spec, i18n.language)}</Badge>
      <Badge color="blue" size="sm">{spec.engine}</Badge>
      <span className="deploy-locked-image">
        {t("catalog.currentImage")}: {currentImage}
       <CopyButton text={`${t("catalog.currentImage")}: ${currentImage}`} label={t("common:copy.code")} size="xs" /></span>
      {spec.image && spec.image !== currentImage && (
        <span className="text-fg-muted">
          {t("catalog.templateImage")}: {spec.image}
        </span>
      )}
      <Badge size="sm">
        {t("templateLock.scenario", {
          value: spec.scenario || t("templateLock.general"),
        })}
      </Badge>
      <Button onClick={onDetails} variant="link">
        {t("templateLock.details")}
      </Button>
    </section>
  );
}
