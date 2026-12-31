import { NumberInput } from "../../ui-kit/NumberInput";
import { Button } from "../../components/ui/button";
import { Badge } from "../../components/ui/badge";
import { Alert } from "../../pages/DeploymentControls";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Input } from "../../components/ui/input";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import CopyButton from "../../components/CopyButton";
import { useDeployFormInstance, useDeployWatch, DeployField, DeployList } from "../../ui-kit/form/DeployForm";
import type { TFunction } from "i18next";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import type { EligibleNode, EngineProfile, EvaluatePdUnit, EvaluateResponse, PdRoleName } from "../../api";
import { launchCommand } from "./launchCommand";
import { degreeInputProps } from "./deployPlacementDegrees";
import { scheduleText } from "./deploySchedule";
import {
  PD_ROLE_ORDER,
  defaultPdMode,
  pdModeOf,
  pdModesForEngine,
  pdModesForVendor,
  pdPolicyValue,
} from "./deployPd";
import PdUnitRow, { PdAutoUnitRow } from "./PdUnitFields";
import { vendorName } from "../../vendorName";

function PdRoleSection({
  role,
  eligibleNodes,
  maxUnits,
  auto,
  profile,
}: {
  role: PdRoleName;
  eligibleNodes?: EligibleNode[];
  maxUnits?: number;
  // The platform places the units: rows count instances, with no node or GPU.
  auto: boolean;
  // Its dictionary states the role degrees' rule (placement_degrees).
  profile?: EngineProfile;
}) {
  const { t } = useTranslation("deploy");
  const roleLabel = t(`pd.role.${role}`);
  const choice = { eligibleNodes };
  return (
    <div className="deploy-node-card">
      <div className="deploy-node-card-head">
        <strong>{roleLabel}</strong>
        <span className="inline-flex items-center gap-[8px]">
          <span>{t("pd.tp")}</span>
          <DeployField
            name={["pd_roles", role, "tp"]}
            noStyle
            rules={[{ required: true, message: t("pd.tpRequired") }]}
          >
            <NumberInput {...degreeInputProps(profile, "tp")} size="sm" aria-label={t("pd.tpAria", { role: roleLabel })} />
          </DeployField>
          <span>{t("pd.pp")}</span>
          <DeployField name={["pd_roles", role, "pp"]} noStyle>
            <NumberInput {...degreeInputProps(profile, "pp")} size="sm" aria-label={t("pd.ppAria", { role: roleLabel })} />
          </DeployField>
        </span>
      </div>
      <DeployList name={["pd_roles", role, "units"]}>
        {(fields, { add, remove }) => (
          <div style={{ width: "100%" }} className="inline-flex flex-col gap-[6px]">
            {fields.map((field, index) =>
              auto ? (
                <PdAutoUnitRow
                  key={field.key}
                  role={role}
                  index={index}
                  removable={fields.length > 1}
                  onRemove={() => remove(field.name)}
                />
              ) : (
                <PdUnitRow
                  key={field.key}
                  role={role}
                  index={index}
                  rootName={["pd_roles", role, "units"]}
                  fieldName={field.name}
                  choice={choice}
                  removable={fields.length > 1}
                  onRemove={() => remove(field.name)}
                />
              ),
            )}
            <Button size="sm" disabled={maxUnits != null && fields.length >= maxUnits} onClick={() => add({})} variant="tertiary" dashed leadingIcon={ConsoleIcon.add}>
              {t("pd.addUnit", { role: roleLabel })}
            </Button>
          </div>
        )}
      </DeployList>
    </div>
  );
}

// PdUnitPreview renders one evaluate unit's fit/node/GPUs/address/reason/
// command - shared by a role's own units and, indented, each unit's
// followers (same EvaluatePdUnit shape, ADR 0028's multi-node extension).
function PdUnitPreview({
  t,
  unit,
  indent,
}: {
  t: TFunction<"deploy">;
  unit: EvaluatePdUnit;
  indent?: boolean;
}) {
  const command = launchCommand(unit);
  return (
    <div
      className="deploy-node-item"
      style={{ alignItems: "flex-start", marginLeft: indent ? 20 : 0 }}
    >
      <Badge status={unit.fits ? "success" : "danger"} size="sm">
        {unit.fits ? t("pd.unitFits") : t("pd.unitDoesNotFit")}
      </Badge>
      <strong>{unit.node_name || unit.node_uuid}</strong>
      <span>
        {(unit.gpus || []).length
          ? unit.gpus!.join(", ")
          : t("pd.gpusAutomatic")}
      </span>
      {unit.address && (
        <span className="text-fg-muted">{unit.address}</span>
      )}
      {!unit.fits && unit.reason && (
        <span className="text-fg-danger">
          {scheduleText(t, unit.reason)}
        </span>
      )}
      {command.command && (
        <code style={{
            whiteSpace: "pre-wrap",
            wordBreak: "break-all",
            margin: 0,
          }}>
          {command.command}
         <CopyButton text={command.script} label={t("common:copy.code")} size="xs" /></code>
      )}
    </div>
  );
}

// PdPreview withholds the answer on screen while a re-evaluation runs: that
// answer describes the previous draft (useDeployEvaluation), and its fits and
// commands would contradict the runtime command section, which is already
// waiting for the new one.
function PdPreview({
  result,
  loading,
  auto,
}: {
  result: EvaluateResponse | null;
  loading: boolean;
  auto: boolean;
}) {
  const { t } = useTranslation("deploy");
  const pd = result?.pd;
  if (!pd?.roles?.length) return null;
  return (
    <div className="deploy-node-card" data-testid="pd-preview">
      <div className="deploy-node-card-head">
        <strong>{auto ? t("pd.previewAutoTitle") : t("pd.previewTitle")}</strong>
      </div>
      {loading ? (
        <span className="text-fg-muted">
          {t("catalog.evaluationPending")}
        </span>
      ) : pd.roles.map((role) => (
        <div key={role.role} style={{ marginBottom: 12 }}>
          <strong>
            {t(`pd.role.${role.role}`)} · TP {role.tp}
            {role.pp && role.pp > 1 ? ` · PP ${role.pp}` : ""}
          </strong>
          <div style={{ width: "100%" }} className="inline-flex flex-col gap-[6px]">
            {role.units.map((unit, index) => (
              <div key={`${role.role}-${unit.node_uuid || index}`}>
                <PdUnitPreview t={t} unit={unit} />
                {(unit.followers || []).length > 0 && (
                  <div style={{ width: "100%", marginTop: 4 }} className="inline-flex flex-col gap-[4px]">
                    <span style={{ marginLeft: 20, fontSize: 12 }} className="text-fg-muted">
                      {t("pd.followersLabel")}
                    </span>
                    {unit.followers!.map((follower, followerIndex) => (
                      <PdUnitPreview
                        key={`${role.role}-${unit.node_uuid || index}-follower-${follower.node_uuid || followerIndex}`}
                        t={t}
                        unit={follower}
                        indent
                      />
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}

// DeployPdSection is the whole PD disaggregation editor: the mode pick, the
// decode and prefill role sections (each its own node/GPU/TP picks, or only
// the instance count and TP when the platform places them), the
// gateway policies, and evaluate's per-unit preview. It carries no state of
// its own - every value lives on the surrounding Form under pd_mode,
// pd_roles, pd_fallback and pd_kv_load_failure, projected onto the wire by
// deployPd.ts's buildPdPlacement.
export default function DeployPdSection({
  eligibleNodes,
  result,
  loading,
  profile,
  auto = false,
}: {
  eligibleNodes?: EligibleNode[];
  result: EvaluateResponse | null;
  loading: boolean;
  profile?: EngineProfile;
  // The platform places the units (placement_mode "auto"): the role sections
  // state how many units and their TP, the preview shows where they would go.
  auto?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const form = useDeployFormInstance();
  const vendor = useDeployWatch("target_vendor", { form, preserve: true }) as
    | string
    | undefined;
  const modes = pdModesForVendor(profile, vendor);
  const errors = useDeployWatch(() => form.getFieldError("pd"), form);
  const pdMode = useDeployWatch("pd_mode", form);
  const mode = pdModeOf(profile, pdMode);
  const fallback = useDeployWatch("pd_fallback", form);
  const kvLoadFailure = useDeployWatch("pd_kv_load_failure", form);
  // The policies a mode allows are the mode's own: a pick another mode
  // allowed falls back to this mode's default, and a policy the mode's
  // engine does not have is not sent at all.
  // A mode picked for another vendor gives way to this vendor's default.
  useEffect(() => {
    if (pdMode && modes.length && !modes.some((item) => item.name === pdMode)) {
      form.setFieldValue("pd_mode", defaultPdMode(profile, vendor));
    }
  }, [form, modes, pdMode, profile, vendor]);
  useEffect(() => {
    if (!mode) return;
    const next = {
      pd_fallback: pdPolicyValue(mode.fallbacks, fallback),
      pd_kv_load_failure: pdPolicyValue(mode.kv_load_failures, kvLoadFailure),
    };
    if (next.pd_fallback !== fallback || next.pd_kv_load_failure !== kvLoadFailure) {
      form.setFieldsValue(next);
    }
  }, [form, mode, fallback, kvLoadFailure]);
  return (
    <div className="deploy-node-card" data-testid="pd-section">
      {modes.length === 0 ? (
        <Alert type="warning" showIcon message={
            pdModesForEngine(profile).length
              ? t("workbench.node.pdVendorUnsupported", {
                  vendor: vendorName(vendor, t),
                })
              : t("pd.engineUnsupported")
          } />
      ) : (
        <>
          <DeployField
            label={t("pd.mode")}
            name="pd_mode"
            rules={[{ required: true, message: t("pd.modeRequired") }]}
          >
            {fieldProps => <OptionSelect {...fieldProps} options={modes.map((item) => ({ value: item.name, label: item.name }))} />}
          </DeployField>
          {mode?.first_request_compiles && (
            <Alert type="info" showIcon message={t("pd.firstRequestCompiles")} style={{ marginBottom: 12 }} />
          )}
          {/* The field errors the server attributes to "placement.pd" (e.g.
              PD_GPU_OVERLAP) land here: this section is the control they are
              attributed beside, with no single input of its own. */}
          <DeployField name="pd" hidden>
            <Input />
          </DeployField>
          {errors.length ? (
                <Alert type="error" showIcon message={errors[0]} style={{ marginBottom: 12 }} />
              ) : null}
          <div className="grid grid-cols-24 gap-x-4 gap-y-4">
            {PD_ROLE_ORDER.map((role) => (
              <div key={role} className="min-w-0 col-span-24 md:col-span-12">
                <PdRoleSection
                  role={role}
                  eligibleNodes={eligibleNodes}
                  maxUnits={mode?.max_units_per_role}
                  auto={auto}
                  profile={profile}
                />
              </div>
            ))}
          </div>
          <div style={{ marginTop: 12 }} className="grid grid-cols-24 gap-x-4 gap-y-4">
            <div className="min-w-0 col-span-24 md:col-span-12">
              <DeployField
                label={t("pd.fallback")}
                name="pd_fallback"
                extra={t("pd.fallbackHelp")}
              >
                {fieldProps => <OptionSelect {...fieldProps} options={(mode?.fallbacks ?? []).map((value) => ({
                    value,
                    label: t(`pd.fallbackOption.${value}`, { defaultValue: value }),
                  }))} />}
              </DeployField>
            </div>
            {(mode?.kv_load_failures ?? []).length > 0 && (
              <div className="min-w-0 col-span-24 md:col-span-12">
                <DeployField
                  label={t("pd.kvLoadFailure")}
                  name="pd_kv_load_failure"
                  extra={t("pd.kvLoadFailureHelp")}
                >
                  {fieldProps => <OptionSelect {...fieldProps} options={mode!.kv_load_failures.map((value) => ({
                      value,
                      label: t(`pd.kvLoadFailureOption.${value}`, { defaultValue: value }),
                    }))} />}
                </DeployField>
              </div>
            )}
          </div>
          <PdPreview result={result} loading={loading} auto={auto} />
        </>
      )}
    </div>
  );
}
