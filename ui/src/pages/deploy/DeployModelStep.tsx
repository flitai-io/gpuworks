import type { EngineProfile, Model } from "../../api";
import DeployParamField from "./DeployParamField";
import { visibleParamSpecs } from "./deployHelpers";
import { useTranslation } from "react-i18next";

export default function DeployModelStep({
  profile,
  engine,
  model,
}: {
  profile?: EngineProfile;
  engine: string;
  model?: Model;
}) {
  const { t } = useTranslation("deploy");
  const modelSpecs = visibleParamSpecs(
    profile,
    engine,
    model?.input_modalities,
    ["model"],
  );
  const multimodalSpecs = visibleParamSpecs(
    profile,
    engine,
    model?.input_modalities,
    ["multimodal"],
  );
  return (
    <div>
      <h4 className="mb-2 text-body font-semibold">{t("modelStep.title")}</h4>
      <div className="grid grid-cols-24 gap-x-4 gap-y-4">
        {modelSpecs.map((spec) => (
          <div key={spec.key} className="min-w-0 col-span-24 md:col-span-12">
            <DeployParamField spec={spec} />
          </div>
        ))}
      </div>
      {multimodalSpecs.length > 0 && (
        <>
          <h5 className="my-4 flex items-center gap-3 font-medium after:flex-1 after:border-t after:border-border">{t("modelStep.multimodal")}</h5>
          <div className="grid grid-cols-24 gap-x-4 gap-y-4">
            {multimodalSpecs.map((spec) => (
              <div key={spec.key} className="min-w-0 col-span-24 md:col-span-12">
                <DeployParamField spec={spec} />
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  );
}
