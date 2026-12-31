import { SuggestInput } from "../../ui-kit/SuggestInput";
import { Alert } from "../../pages/DeploymentControls";
import { useDeployFormInstance, useDeployWatch } from "../../ui-kit/form/DeployForm";
import { useTranslation } from "react-i18next";
import type {
  AcquisitionResult,
  ImageCatalogEntry,
  ImageOption,
  ProductWarning,
} from "../../api";
import { engineDisplayName } from "../../engineLabels";
import { warningText } from "./deployWarnings";
import { useControlLocked } from "./DeployEditContext";

// `evaluated` separates "the server has not answered yet" from "the server
// answered and could not resolve an image". Without it a failed evaluation —
// which returns no acquisition at all — is indistinguishable from a pending
// one, and the row waits forever on a request that already came back.
export default function DeployImageRow({
  acquisition,
  evaluated = false,
  images = [],
  warnings = [],
}: {
  acquisition?: AcquisitionResult;
  evaluated?: boolean;
  images?: ImageCatalogEntry[];
  warnings?: ProductWarning[];
}) {
  const { t } = useTranslation("deploy");
  const form = useDeployFormInstance();
  const engineLocked = useControlLocked("engine");
  const selectedImage = useDeployWatch("image", { form, preserve: true }) as
    string | undefined;
  const templateID = useDeployWatch("template_id", { form, preserve: true });
  const image = acquisition?.image;
  const canonicalImage = image?.image?.trim() || "";
  const compatibleOptions = (image?.options || []).filter(
    (option) => option.compatible,
  );
  const selectableOptions: ImageOption[] =
    compatibleOptions.some((option) => option.image === canonicalImage) ||
    !canonicalImage
      ? compatibleOptions
      : [
          { image: canonicalImage, reason: "selected_image", compatible: true },
          ...compatibleOptions,
        ];
  const effectiveImage = selectedImage || canonicalImage || "";
  const entry = (option: ImageOption) => ({
    value: option.image,
    label: (
      <span className="deploy-image-option">
        <span className="whitespace-normal wrap-anywhere">{option.image}</span>
        {option.engine && (
          <span className="deploy-image-option-engine">
            {[engineDisplayName(option.engine), option.engine_version]
              .filter(Boolean)
              .join(" ")}
          </span>
        )}
      </span>
    ),
  });
  const ownEngine = selectableOptions.filter((option) => !option.selects_engine);
  const otherEngines = selectableOptions.filter(
    (option) => option.selects_engine,
  );

  return (
    <div className="deploy-workbench-row">
      <div className="deploy-workbench-label">
        {t("workbench.acquisition.imageTitle")}
      </div>
      <div className="deploy-workbench-body deploy-image-picker">
        <SuggestInput aria-label={t("workbench.acquisition.imageOptions")} value={effectiveImage} options={[
            ...ownEngine.map(entry),
            ...(otherEngines.length
              ? [
                  {
                    label: t("workbench.acquisition.imageOtherEngines"),
                    options: otherEngines.map(entry),
                  },
                ]
              : []),
          ]} onChange={(value: string) => {
            const same = (ref: string) =>
              ref.toLowerCase() === value.toLowerCase();
            // A typed reference is not among the options; the catalog entry
            // then says which engine the image belongs to.
            const engine =
              otherEngines.find((option) => same(option.image))
                ?.selects_engine ??
              images.find((candidate) => same(candidate.image_ref))?.engine;
            // The image follows the engine; an edit cannot change the engine.
            if (!templateID && engine && !engineLocked) {
              form.setFieldsValue({ image: value, engine });
              return;
            }
            form.setFieldValue("image", value);
          }} placeholder={t("catalog.imagePlaceholder")} className="deploy-image-select" />
        {!acquisition && !evaluated && (
          <span className="text-fg-muted">
            {t("workbench.acquisition.loading")}
          </span>
        )}
        {!acquisition && evaluated && !selectedImage && (
          <Alert type="error" showIcon message={t("workbench.acquisition.unavailable")} />
        )}
        {acquisition && !canonicalImage && !selectedImage && (
          <Alert type="warning" showIcon message={t("workbench.acquisition.imageUnavailable")} description={
              warnings.find((warning) => warning.code.startsWith("IMAGE_"))
                ? warningText(
                    t,
                    warnings.find((warning) =>
                      warning.code.startsWith("IMAGE_"),
                    )!,
                  )
                : t("workbench.acquisition.imageUnavailableDescription")
            } />
        )}
        {selectedImage &&
          !images.some(
            (candidate) =>
              candidate.image_ref.toLowerCase() === selectedImage.toLowerCase(),
          ) && (
            <Alert type="warning" showIcon message={t("catalog.imageUnverified")} />
          )}
        <span className="text-fg-muted">
          {t("workbench.acquisition.imageSelectionDescription")}
        </span>
      </div>
    </div>
  );
}
