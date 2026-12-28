import { Switch } from "../../ui-kit/Switch";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { Alert } from "../../pages/DeploymentControls";
import { useDeployFormInstance, useDeployWatch } from "../../ui-kit/form/DeployForm";
import type { EngineProfile, Model } from "../../api";
import DeployParamField from "./DeployParamField";
import {
  kvTierSpecs,
  memoryTierEnabledField,
  memoryTierKey,
  visibleParamSpecs,
} from "./deployHelpers";
import { useCompositeFlagParam } from "./deployParamApplicability";
import { useTranslation } from "react-i18next";

export default function DeployPerformanceStep({
  profile,
  engine,
  model,
}: {
  profile?: EngineProfile;
  engine: string;
  model?: Model;
}) {
  const { t } = useTranslation("deploy");
  const form = useDeployFormInstance();
  const specs = visibleParamSpecs(
    profile,
    engine,
    model?.input_modalities,
    ["performance"],
  );
  const speculative = visibleParamSpecs(
    profile,
    engine,
    model?.input_modalities,
    ["speculative"],
  );
  const advanced = visibleParamSpecs(
    profile,
    engine,
    model?.input_modalities,
    ["performance_advanced"],
  );
  // The dictionary's depends_on relation owns tier membership; kvTierSpecs is
  // its one reader.
  const { memory: memorySpec, disk: diskSpec, companions: diskCompanions } =
    kvTierSpecs(specs);
  // The tier switches set fields whose DeployField only mounts once the tier is
  // on, so they must watch the store itself (preserve) or they would never see
  // the value they just wrote and could not be turned on at all. The disk
  // tier's switch is the parameter itself; the memory tier keeps a card
  // position so its edited size survives the tier being off.
  const memoryValue = Number(
    useDeployWatch(memoryTierKey, { form, preserve: true }) || 0,
  );
  const diskValue = Boolean(
    useDeployWatch("kv_disk_offload", { form, preserve: true }),
  );
  const memoryIntent = useDeployWatch(memoryTierEnabledField, {
    form,
    preserve: true,
  });
  const memoryDesired =
    memoryIntent === undefined ? memoryValue > 0 : Boolean(memoryIntent);
  const memoryEnabled = memoryDesired && memoryValue > 0;
  const diskEnabled = memoryEnabled && diskValue;
  const diskComposite = useCompositeFlagParam(diskSpec?.key || "");
  const diskCompositeLabel = diskComposite
    ? t(
        diskComposite.source === "template_args"
          ? "workbench.setByTemplate"
          : "workbench.setByExtraArgs",
        { flag: diskComposite.flag },
      )
    : undefined;
  const tierAuxiliary = new Set([
    memoryTierKey,
    "kv_disk_offload",
    ...diskCompanions.map((spec) => spec.key),
  ]);
  const regular = specs.filter((spec) => !tierAuxiliary.has(spec.key));
  return (
    <div>
      <h4 className="mb-2 text-body font-semibold">{t("performance.title")}</h4>
      <div className="grid grid-cols-24 gap-x-4 gap-y-4">
        {regular.map((spec) => (
          <div
            key={spec.key}
            className={spec.control === "segmented" || spec.control === "slider" ? "col-span-24" : "col-span-24 md:col-span-12"}
          >
            <DeployParamField spec={spec} />
          </div>
        ))}
      </div>
      {memorySpec && (
        <>
          <h5 className="my-4 flex items-center gap-3 font-medium after:flex-1 after:border-t after:border-border">{t("performance.kvTiers")}</h5>
          <div className="deploy-kv-tier">
            <strong>{t("performance.gpuTier")}</strong>
            <span className="text-fg-muted">
              {t("performance.gpuTierHelp")}
            </span>
          </div>
          <div className="deploy-kv-tier">
            <span style={{ width: "100%", justifyContent: "space-between" }} className="inline-flex items-center gap-2">
              <div>
                <strong>
                  {t("performance.cpuTier")}
                </strong>
                <br />
                <span className="text-fg-muted">
                  {t("performance.cpuTierHelp")}
                </span>
              </div>
              <Switch label={t("performance.cpuTier")} labelVisibility="sr-only" checked={memoryDesired} onCheckedChange={(checked) =>
                  form.setFieldValue(memoryTierEnabledField, checked)
                } />
            </span>
            {memoryDesired && (
              <DeployParamField
                spec={memorySpec}
                rules={[
                  {
                    required: true,
                    message: t("performance.memoryCapacityRequired"),
                  },
                  {
                    validator: (_, value) =>
                      Number(value) > 0
                        ? Promise.resolve()
                        : Promise.reject(
                            new Error(t("performance.memoryCapacityRequired")),
                          ),
                  },
                ]}
              />
            )}
          </div>
          {diskSpec && (
            <div className="deploy-kv-tier">
              <span style={{ width: "100%", justifyContent: "space-between" }} className="inline-flex items-center gap-2">
                <div>
                  <strong>
                    {t("performance.diskTier")}
                  </strong>
                  <br />
                  <span className="text-fg-muted">
                    {!diskEnabled && diskCompositeLabel
                      ? diskCompositeLabel
                      : t(memoryEnabled ? "performance.diskTierHelp" : "workbench.kv.memoryRequired")}
                  </span>
                </div>
                <Switch
                  label={t("performance.diskTier")}
                  labelVisibility="sr-only"
                  checked={diskValue}
                  disabled={!memoryEnabled}
                  onCheckedChange={(checked) =>
                    form.setFieldValue(
                      "kv_disk_offload",
                      checked ? true : diskComposite ? undefined : false,
                    )
                  }
                />
              </span>
              {diskEnabled && (
                <div style={{ marginTop: 12 }} className="grid grid-cols-24 gap-x-4 gap-y-4">
                  {diskCompanions.map((spec) => (
                    <div key={spec.key} className={spec.control === "path" ? "col-span-24" : "col-span-24 md:col-span-12"}>
                      <DeployParamField spec={spec} />
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </>
      )}
      {speculative.length > 0 && (
        <>
          <h5 className="my-4 flex items-center gap-3 font-medium after:flex-1 after:border-t after:border-border">{t("performance.speculative")}</h5>
          <div className="grid grid-cols-24 gap-x-4 gap-y-4">
            {speculative.map((spec) => (
              <div key={spec.key} className="min-w-0 col-span-24 md:col-span-12">
                <DeployParamField spec={spec} />
              </div>
            ))}
          </div>
        </>
      )}
      {advanced.length > 0 && (
        <Accordion type="multiple"><AccordionItem value="advanced">
          <AccordionTrigger>{t("performance.advanced")}</AccordionTrigger>
          <AccordionContent>
                <div className="grid grid-cols-24 gap-x-4 gap-y-4">
                  {advanced.map((spec) => (
                    <div key={spec.key} className="min-w-0 col-span-24 md:col-span-12">
                      <DeployParamField spec={spec} />
                    </div>
                  ))}
                </div>
              </AccordionContent>
        </AccordionItem></Accordion>
      )}
      {engine === "sglang" && (
        <Alert type="info" showIcon message={t("performance.sglangNotice")} />
      )}
    </div>
  );
}
