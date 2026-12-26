import { Alert } from "../../pages/DeploymentControls";
import { useDeployFormInstance, useDeployWatch } from "../../ui-kit/form/DeployForm";
import WarningCommandFixes from "./WarningCommandFixes";
import { useTranslation } from "react-i18next";
import type { EvaluateResponse } from "../../api";
import VRAMBreakdown from "../../components/VRAMBreakdown";
import { templateImageToRestore, warningKey, warningText } from "./deployWarnings";
import { diskRegistrationModelID, scheduleText } from "./deploySchedule";
import ModelDiskRegistrationLink from "./ModelDiskRegistrationLink";
import EvictionSuggestionAlert from "./EvictionSuggestion";
import { APIError } from "../../apiError";
import DeployDiagnostics from "./DeployDiagnostics";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { Button } from "../../components/ui/button";

export default function DeployStepSummary({
  result,
  error,
  failure,
  loading,
  onReevaluate,
}: {
  result: EvaluateResponse | null;
  error: string | null;
  failure?: Error | null;
  loading: boolean;
  onReevaluate?: () => void;
}) {
  const { t } = useTranslation("deploy");
  const form = useDeployFormInstance();
  // A hand-written command owns the launch configuration, so the estimator has
  // nothing to read: say so instead of showing numbers from a configuration
  // the instance will not start with (ADR 0020 decision 6).
  const manualCommand =
    useDeployWatch("command_mode", { form, preserve: true }) === "manual";
  const replicas = Number(
    useDeployWatch("replicas", { form, preserve: true }) || 1,
  );
  const warnings = result?.warnings ?? [];
  const fieldErrorCount = result?.errors?.length ?? 0;
  // A failed evaluation says why, in the scheduler's own words. The summary used
  // to announce a "startup memory check" for every failure, which was wrong for
  // each of the ones that were not about memory — a tensor parallel that cannot
  // divide the model's heads, an image the node cannot run, a template whose
  // model does not resolve (that last one arrives as its own warning).
  const planFailure =
    result?.plan && !result.plan.ok
      ? scheduleText(t, result.plan.message) || t("eval.noPlan")
      : "";
  const registrationModelId = diskRegistrationModelID(result?.plan?.message);
  const conclusion = loading ? (
    <span className="text-fg-warning">{t("summary.loading")}</span>
  ) : error ? (
    <Alert type="error" showIcon message={error} />
  ) : !result ? (
    <span className="text-fg-muted">
      {t("summary.selectModelNode")}
    </span>
  ) : result.skipped ? (
    <Alert type="info" showIcon message={t("summary.evaluationSkipped")} description={t("summary.weightUnknown")} />
  ) : !result.ok ? (
    planFailure ? (
      <Alert
        className="deploy-evaluation-error"
        type="error"
        showIcon
        message={planFailure}
        action={registrationModelId ? <ModelDiskRegistrationLink modelId={registrationModelId} /> : undefined}
      />
    ) : fieldErrorCount > 0 ? (
      // The errors themselves sit beside their fields; the summary says the
      // draft did not pass, instead of staying blank.
      <Notice tone="danger" role="alert" title={t("summary.fieldErrors", { count: fieldErrorCount })} />
    ) : null
  ) : replicas > 1 ? (
    <Alert
      type="info"
      showIcon
      message={<span className="inline-flex items-center gap-1">{t("catalog.replicaEstimate", { count: replicas })}<HelpTip content={t("catalog.replicaEstimateHelp")} /></span>}
    />
  ) : warnings.some((warning) => warning.severity === "error") ? (
    null
  ) : warnings.some((warning) => warning.code !== "POOLING_TASK_CHANGED") ? (
    <span className="text-fg-warning">{t("summary.risk")}</span>
  ) : (
    <span className="text-fg-success">{t("summary.passed")}</span>
  );
  return (
    <div
      className={`deploy-step-summary${result && !result.ok ? " is-risky" : ""}`}
    >
      <div style={{ width: "100%" }} className="inline-flex flex-col gap-[5px]">
        <strong>{t("summary.title")}</strong>
        {conclusion}
        {!loading && <DeployDiagnostics
          report={failure instanceof APIError ? failure.diagnostics : result?.diagnostics}
          requestId={failure instanceof APIError ? failure.requestId : result?.request_id}
        />}
        {warnings.map((warning) => {
          if (warning.code === "POOLING_TASK_CHANGED") {
            return <Notice key={warningKey(warning)} role="status" title={warningText(t, warning)} />;
          }
          const templateImage = templateImageToRestore(warning);
          return (
            <Alert
              key={warningKey(warning)}
              type={warning.severity ?? "warning"}
              showIcon
              message={warningText(t, warning)}
              description={<WarningCommandFixes warning={warning} />}
              action={templateImage ? (
                <Button variant="link" size="sm" onClick={() => form.setFieldValue("image", templateImage)}>
                  {t("catalog.restoreTemplateImage")}
                </Button>
              ) : undefined}
            />
          );
        })}
        {result?.eviction?.map((suggestion) => (
          <EvictionSuggestionAlert
            key={suggestion.instance_uuid}
            suggestion={suggestion}
            onSlept={onReevaluate}
          />
        ))}
        {replicas > 1 && result?.plan_scope === "per_replica" && (
          <span className="text-fg-muted">
            {t("catalog.perReplicaCapacity")}
          </span>
        )}
        {manualCommand ? (
          <Alert type="info" showIcon message={t("launchConfig.manualEstimate")} description={t("launchConfig.manualEstimateDetail")} />
        ) : (
          result?.breakdown &&
          !result.skipped && <VRAMBreakdown breakdown={result.breakdown} />
        )}
      </div>
    </div>
  );
}
