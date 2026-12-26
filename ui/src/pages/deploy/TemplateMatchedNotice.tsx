import { Alert } from "../../pages/DeploymentControls";
import { useTranslation } from "react-i18next";
import type { EvaluateResponse } from "../../api";

export default function TemplateMatchedNotice({
  result,
}: {
  result?: EvaluateResponse | null;
  onSwitch?: () => void;
}) {
  const { t } = useTranslation("deploy");
  if (!result?.matched_by) return null;
  return (
    <Alert type="info" showIcon message={t("confirm.templateMatch.configured", {
        label: result.template_spec_name || "spec",
      })} description={
        <span title={result.matched_by} className="text-fg-muted">
          {result.matched_by}
        </span>
      } />
  );
}
