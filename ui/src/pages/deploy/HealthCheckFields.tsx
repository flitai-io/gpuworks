import { Checkbox } from "../../pages/DeploymentControls";
import { NumberInput } from "../../ui-kit/NumberInput";
import { useDeployFormInstance, useDeployWatch, DeployField } from "../../ui-kit/form/DeployForm";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { HealthCheckHelp } from "../../components/DeploymentHealth";

// The server's bounds for health_check_threshold_sec
// (store.HealthCheckThresholdSec*) and the threshold it takes when none is
// stated.
const thresholdMin = 1;
const thresholdMax = 600;
const thresholdDefault = 60;

// HealthCheckBox is health_check's control. Unstated, the server turns the
// check on for a draft it can check, so the box shows exactly that; a draft
// it cannot check offers no check. Whether it can is the evaluation's
// health_checkable, which the box only displays.
function HealthCheckBox({
  value,
  onChange,
  checkable,
}: {
  value?: boolean;
  onChange?: (value: boolean | undefined) => void;
  // The server's answer; undefined until the evaluation has given one, which
  // is not "cannot be checked": a choice already in the form (a deployment's
  // own) must stay.
  checkable: boolean | undefined;
}) {
  const { t } = useTranslation("common");
  useEffect(() => {
    // A choice made for a model that could be checked does not carry over
    // to one that cannot.
    if (checkable === false && value === true) onChange?.(undefined);
  }, [checkable, value, onChange]);
  return (
    <Checkbox checked={checkable === true && (value ?? true)} disabled={checkable !== true} onChange={(e) => onChange?.(e.target.checked)}>
      {t("healthCheck.enable")}
    </Checkbox>
  );
}

// HealthCheckFields are the deployment's health check settings: on or off,
// and how long a check waits.
export default function HealthCheckFields({
  healthCheckable,
}: {
  // The evaluation's health_checkable for the draft; undefined until known.
  healthCheckable?: boolean;
}) {
  const { t } = useTranslation("common");
  const form = useDeployFormInstance();
  const stated = useDeployWatch("health_check", { form, preserve: true }) as
    boolean | undefined;
  const on = healthCheckable === true && (stated ?? true);
  return (
    <DeployField
      label={
        <span className="inline-flex items-center gap-[4px]">
          {t("healthCheck.title")}
          <HealthCheckHelp />
        </span>
      }
      extra={
        healthCheckable === false ? t("healthCheck.unsupported") : undefined
      }
    >
      <span className="inline-flex items-center flex-wrap gap-[12px]">
        <DeployField name="health_check" noStyle>
          <HealthCheckBox checkable={healthCheckable} />
        </DeployField>
        <DeployField name="health_check_threshold_sec" noStyle>
          <NumberInput
            aria-label={t("healthCheck.threshold")}
            min={thresholdMin}
            max={thresholdMax}
            precision={0}
            placeholder={String(thresholdDefault)}
            disabled={!on}
            style={{ width: 200 }}
            unit={t("healthCheck.seconds")}
            lead={t("healthCheck.threshold")}
          />
        </DeployField>
      </span>
    </DeployField>
  );
}
