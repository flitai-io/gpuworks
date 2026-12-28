import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { Badge } from "../../components/ui/badge";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { DeployField } from "../../ui-kit/form/DeployForm";
// Advanced/expert parameter fold: dictionary fields not on the quick
// surface, the custom-args textarea, and the selected spec's residual
// template arguments (read-only).
import { useTranslation } from "react-i18next";
import type { EngineParamSpec } from "../../api";
import DeployParamField from "./DeployParamField";
import { HelpTip } from "../../ui-kit/HelpTip";

type Props = {
  advancedSpecs: EngineParamSpec[];
  manualCommand: boolean;
  templateArgs: string[];
};

export default function DeployAdvancedSection({
  advancedSpecs,
  manualCommand,
  templateArgs,
}: Props) {
  const { t } = useTranslation("deploy");
  return (
    <Accordion type="multiple" className="deploy-advanced-collapse"><AccordionItem value="advanced">
          <AccordionTrigger className="deploy-advanced-trigger">{t("workbench.advanced.title")}</AccordionTrigger>
          <AccordionContent>
            <div className="deploy-advanced-content">
              {advancedSpecs.length > 0 && (
                <div className="deploy-resource-grid">
                  {advancedSpecs.map((spec) => (
                    <DeployParamField key={spec.key} spec={spec} />
                  ))}
                </div>
              )}
              <DeployField
                label={t("advanced.customArgs")}
                name="extra_args"
                extra={<span className="inline-flex items-center gap-1">{t("launchConfig.extraArgsLine")}<HelpTip content={t("launchConfig.extraArgsHelp")} /></span>}
              >
                <AutoTextarea disabled={manualCommand} minRows={2} maxRows={8} />
              </DeployField>
              {templateArgs.length > 0 && (
                <div className="deploy-template-args">
                  <strong>
                    {t("launchConfig.templateArgs")}
                  </strong>
                  <div className="deploy-template-args-list">
                    {templateArgs.map((arg, index) => (
                      <Badge key={`${index}-${arg}`} size="sm">{arg}</Badge>
                    ))}
                  </div>
                  <span className="text-fg-muted">
                    {t("launchConfig.templateArgsHint")}
                  </span>
                </div>
              )}
            </div>
          </AccordionContent>
        </AccordionItem></Accordion>
  );
}
