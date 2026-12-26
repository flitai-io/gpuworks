import { Input } from "../../components/ui/input";
import { Button } from "../../components/ui/button";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Checkbox } from "../../pages/DeploymentControls";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useDeployFormInstance, useDeployWatch, DeployField, DeployList } from "../../ui-kit/form/DeployForm";
import { useReducer, useRef } from "react";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../api";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { HelpTip } from "../../ui-kit/HelpTip";
import ModelPicker from "./ModelPicker";

type Props = {
  // The engine profile's /dev/shm size, which the server sends. It is only the
  // base of the launch's size: the server adds the CPU memory tier to it.
  shmDefaultBytes?: number;
  // The /dev/shm size the evaluated draft resolves to; an empty field takes it.
  // Absent before the first evaluation, and under --ipc=host (no size stated).
  shmResolvedBytes?: number;
  // The cluster's instance start timeout (settings, deployment group); an
  // empty field keeps following it.
  startTimeoutDefaultSec?: number;
};

const gib = 1 << 30;

// The deploy form's container override rows: environment, docker arguments,
// /dev/shm and extra mounts (CONTEXT.md, 容器覆盖). Quick and Expert render the
// same fields of one form, so the field names are fixed here.
const envName = "container_env_rows";
const mountsName = "container_mount_rows";
const dockerArgsName = "container_docker_args";
const envUnsetName = "container_env_unset";
const shmName = "container_shm_gib";
// The instance health budget is a deployment field of its own
// (start_timeout_sec), not a container override; it sits here because it is
// part of how the runtime is started.
const startTimeoutName = "start_timeout_sec";
const envAddID = "container-overrides-env-add";
const mountAddID = "container-overrides-mount-add";
const dockerArgsID = "container-overrides-docker-args";
const envUnsetID = "container-overrides-env-unset";
const shmID = "container-overrides-shm";
const startTimeoutID = "container-overrides-start-timeout";
// The server's bounds for start_timeout_sec (store.DeploymentStartTimeoutSec*).
const startTimeoutMin = 60;
const startTimeoutMax = 24 * 60 * 60;

export default function ContainerOverridesEditor({
  shmDefaultBytes,
  shmResolvedBytes,
  startTimeoutDefaultSec,
}: Props) {
  const { t } = useTranslation("deploy");
  const form = useDeployFormInstance();
  const pastedArgs = useRef<string[] | null>(null);
  const shmDefaultGiB = shmDefaultBytes ? shmDefaultBytes / gib : undefined;
  // A stated size is what the draft resolves to, so it says nothing about what
  // an empty field would take.
  const shmStated = useDeployWatch(shmName, { form, preserve: true });
  const shmResolvedGiB =
    shmResolvedBytes && !shmStated
      ? +(shmResolvedBytes / gib).toFixed(2)
      : undefined;
  // What an empty field takes: the draft's resolved size once the server has
  // stated it, the engine default (without the tier) until then.
  const shmEmptyGiB = shmResolvedGiB ?? shmDefaultGiB;
  // A row's source is read off the fields it states at render; switching it
  // writes the form without re-rendering this component, so it asks to.
  const [, rerender] = useReducer((count: number) => count + 1, 0);
  return (
    <div style={{ width: "100%" }} className="inline-flex flex-col gap-[8px]">
      <DeployField
        label={t("containerOverrides.environment")}
        htmlFor={envAddID}
        extra={t("containerOverrides.environmentHelp")}
        style={{ marginBottom: 0 }}
      >
        <DeployList name={envName}>
          {(fields, { add, remove }, { errors }) => (
            <div style={{ width: "100%" }} className="inline-flex flex-col gap-[4px]">
              {fields.map(({ key, ...field }) => (
                <div className="flex items-center gap-2 flex-wrap image-defaults-env-row" key={key}>
                  <div style={{ flex: "1" }}>
                    <DeployField
                      name={[envName, field.name, "key"]}
                      rules={[
                        {
                          pattern: /^[A-Za-z_][A-Za-z0-9_]*$/,
                          message: t("containerOverrides.invalidKey"),
                        },
                      ]}
                      noStyle
                    >
                      <Input placeholder="KEY" />
                    </DeployField>
                  </div>
                  <div style={{ flex: "2" }}>
                    <DeployField name={[envName, field.name, "value"]} noStyle>
                      <Input placeholder="VALUE" />
                    </DeployField>
                  </div>
                  <div>
                    <Button
                      aria-label={t("containerOverrides.deleteEnvironmentAria")}
                      onClick={() => remove(field.name)}
                      variant="ghost"
                      iconOnly
                    ><ConsoleIcon.delete /></Button>
                  </div>
                </div>
              ))}
              <Button
                id={envAddID}
                size="sm"
                aria-label={t("containerOverrides.addEnvironment")}
                onClick={() => add({ key: "", value: "" })}
                variant="tertiary"
                dashed
                leadingIcon={ConsoleIcon.add}
                className="self-start"
              >
                {t("containerOverrides.addEnvironment")}
              </Button>
              {errors.length > 0 && (
                <div role="alert" className="text-fg-danger text-label">
                  {errors.join(" · ")}
                </div>
              )}
            </div>
          )}
        </DeployList>
      </DeployField>
      <DeployField
        label={t("containerOverrides.envUnset")}
        htmlFor={envUnsetID}
        extra={<span className="inline-flex items-center gap-1">{t("containerOverrides.envUnsetLine")}<HelpTip content={t("containerOverrides.envUnsetHelp")} /></span>}
        style={{ marginBottom: 0 }}
      >
        <DeployField name={envUnsetName} noStyle>
          <MultiSelect id={envUnsetID} placeholder="HF_HUB_OFFLINE" allowCreate separators={[",", " ", "\n"]} clearable={false} />
        </DeployField>
      </DeployField>
      <DeployField
        label={t("containerOverrides.dockerArgs")}
        htmlFor={dockerArgsID}
        extra={t("containerOverrides.dockerArgsHelp")}
        style={{ marginBottom: 0 }}
      >
        <div
          onPasteCapture={event => {
            const input = event.target;
            const text = event.clipboardData.getData("text");
            if (!(input instanceof HTMLInputElement) || input.disabled || !/[\r\n]/.test(text)) return;
            // MultiSelect clears the editable text after a multi-line paste. Preserve
            // argument whitespace before it normalizes each line as a tag.
            const { value, selectionStart, selectionEnd } = input;
            const lines = value.slice(0, selectionStart ?? value.length) + text + value.slice(selectionEnd ?? value.length);
            const existing = (form.getFieldValue(dockerArgsName) as string[] | undefined) ?? [];
            pastedArgs.current = [...new Set([...existing, ...lines.split(/\r\n?|\n/).filter(line => line.trim())])];
          }}
          onPaste={() => {
            // A normalized duplicate may not have triggered onChange at all.
            const args = pastedArgs.current;
            pastedArgs.current = null;
            if (args && args.length !== (form.getFieldValue(dockerArgsName) as string[] | undefined)?.length && args.length) {
              form.change([dockerArgsName], args);
            }
          }}
        >
          <DeployField name={dockerArgsName} noStyle normalize={next => pastedArgs.current ?? next}>
            <MultiSelect
              id={dockerArgsID}
              placeholder={t("containerOverrides.dockerArgsPlaceholder")}
              allowCreate
              separators={["\n"]}
              clearable={false}
            />
          </DeployField>
        </div>
      </DeployField>
      <DeployField
        label={t("containerOverrides.shm")}
        htmlFor={shmID}
        name={shmName}
        extra={
          <span className="inline-flex items-center gap-1">
            {shmResolvedGiB
              ? t("containerOverrides.shmEmptyResolved", { size: shmResolvedGiB })
              : shmDefaultGiB
                ? t("containerOverrides.shmEmptyDefault", { size: shmDefaultGiB })
                : t("containerOverrides.shmEmptyEngine")}
            <HelpTip content={t("containerOverrides.shmHelp")} />
          </span>
        }
        style={{ marginBottom: 0 }}
      >
        <NumberInput
          id={shmID}
          min={0}
          step={1}
          precision={2}
          placeholder={shmEmptyGiB ? String(shmEmptyGiB) : undefined}
          style={{ width: 200 }}
          unit="GiB"
        />
      </DeployField>
      <DeployField
        label={t("containerOverrides.startTimeout")}
        htmlFor={startTimeoutID}
        name={startTimeoutName}
        extra={
          <span className="inline-flex items-center gap-1">
            {startTimeoutDefaultSec
              ? t("containerOverrides.startTimeoutEmptyDefault", {
                  seconds: startTimeoutDefaultSec,
                })
              : t("containerOverrides.startTimeoutEmpty")}
            <HelpTip content={t("containerOverrides.startTimeoutHelp")} />
          </span>
        }
        style={{ marginBottom: 0 }}
      >
        <NumberInput id={startTimeoutID} min={startTimeoutMin} max={startTimeoutMax} step={60} precision={0} placeholder={
            startTimeoutDefaultSec ? String(startTimeoutDefaultSec) : undefined
          } style={{ width: 200 }} unit={t("containerOverrides.seconds")} />
      </DeployField>
      <DeployField
        label={t("containerOverrides.mounts")}
        htmlFor={mountAddID}
        extra={<span className="inline-flex items-center gap-1">{t("containerOverrides.mountsLine")}<HelpTip content={t("containerOverrides.mountsHelp")} /></span>}
        style={{ marginBottom: 0 }}
      >
        <DeployList name={mountsName}>
          {(fields, { add, remove }, { errors }) => (
            <div style={{ width: "100%" }} className="inline-flex flex-col gap-[4px]">
              {fields.map(({ key, ...field }) => {
                const row = (form.getFieldValue([mountsName, field.name]) ?? {}) as MountRow;
                const source = mountSource(row);
                const setSource = (next: MountSource) => {
                  // A row mounts one source: switching clears the others, and
                  // a model row is read-only and for models by default.
                  const current = form.getFieldValue([mountsName, field.name]) ?? {};
                  const cleared: MountRow = {
                    ...current,
                    host_path: undefined,
                    volume: undefined,
                    model_id: undefined,
                  };
                  if (next === "host") cleared.host_path = "";
                  if (next === "model") {
                    cleared.model_id = null;
                    cleared.read_only = true;
                    cleared.purpose = "models";
                  }
                  form.setFieldValue([mountsName, field.name], cleared);
                  rerender();
                };
                return (
                  <div className="flex items-center gap-2 flex-wrap image-defaults-mount-row" key={key}>
                    <div style={{ flex: "1",  minWidth: 0  }}>
                      <div style={{ display: "flex", gap: 8, minWidth: 0 }}>
                        <div style={{ flex: "0 0 112px", minWidth: 0 }}>
                          <OptionSelect
                            aria-label={t("containerOverrides.sourceLabel")}
                            value={source}
                            onChange={(next) => setSource(next as MountSource)}
                            options={[
                              { value: "host", label: t("containerOverrides.source.host") },
                              { value: "model", label: t("containerOverrides.source.model") },
                              // A named volume can only be read off a stored
                              // row; the form offers it only to keep one.
                              ...(source === "volume"
                                ? [{ value: "volume", label: t("containerOverrides.source.volume") }]
                                : []),
                            ]}
                          />
                        </div>
                        <div style={{ flex: 1, minWidth: 0 }}>
                          <DeployField
                            name={[mountsName, field.name, sourceField[source]]}
                            noStyle
                          >
                            {source === "model" ? (
                              <MountModelPicker />
                            ) : (
                              <Input placeholder={t(
                                  source === "volume"
                                    ? "containerOverrides.volumePlaceholder"
                                    : "containerOverrides.hostPathPlaceholder",
                                )} />
                            )}
                          </DeployField>
                        </div>
                      </div>
                    </div>
                    <div style={{ flex: "1" }}>
                      <DeployField
                        name={[mountsName, field.name, "container_path"]}
                        noStyle
                      >
                        <Input placeholder={t(
                            source === "model"
                              ? "containerOverrides.modelContainerPathPlaceholder"
                              : "containerOverrides.containerPathPlaceholder",
                          )} />
                      </DeployField>
                    </div>
                    <div style={{ flex: "0 0 125px" }}>
                      <DeployField
                        name={[mountsName, field.name, "purpose"]}
                        noStyle
                      >
                        {fieldProps => <OptionSelect {...fieldProps} style={{ width: "100%" }} options={[
                            {
                              value: "models",
                              label: t("containerOverrides.purpose.models"),
                            },
                            { value: "kv-cache", label: "KV Cache" },
                            {
                              value: "data",
                              label: t("containerOverrides.purpose.data"),
                            },
                            {
                              value: "scratch",
                              label: t("containerOverrides.purpose.scratch"),
                            },
                          ]} placeholder={t("containerOverrides.purpose.label")} />}
                      </DeployField>
                    </div>
                    <div style={{ flex: "0 0 72px" }}>
                      <DeployField
                        name={[mountsName, field.name, "read_only"]}
                        valuePropName="checked"
                        noStyle
                      >
                        {/* The server mounts a model read-only whatever the
                            row says; the box shows that instead of offering
                            a choice it would not honor. */}
                        <Checkbox disabled={source === "model"}>
                          {t("containerOverrides.readOnly")}
                        </Checkbox>
                      </DeployField>
                    </div>
                    <div>
                      <Button aria-label={t("containerOverrides.deleteMountAria")} onClick={() => remove(field.name)} variant="ghost" iconOnly><ConsoleIcon.delete /></Button>
                    </div>
                  </div>
                );
              })}
              <Button id={mountAddID} className="self-start" size="sm" aria-label={t("containerOverrides.addMount")} onClick={() =>
                  add({ host_path: "", container_path: "", purpose: "data" })
                } variant="tertiary" dashed leadingIcon={ConsoleIcon.add}>
                {t("containerOverrides.addMount")}
              </Button>
              {/* The list itself, not a row, carries an error the server
                  attributes to the whole mounts section (e.g. a duplicate
                  container target); without this the message never renders. */}
              {errors.map(error => <div key={error} role="alert" className="text-fg-danger">{error}</div>)}
            </div>
          )}
        </DeployList>
      </DeployField>
    </div>
  );
}

// MountRow is one extra mount row as the form holds it. model_id is null on a
// model row whose model is not picked yet.
type MountRow = {
  host_path?: string;
  volume?: string;
  model_id?: number | null;
  container_path?: string;
  purpose?: string;
  read_only?: boolean;
};

type MountSource = "host" | "volume" | "model";

// sourceField is the row field each source states.
const sourceField: Record<MountSource, keyof MountRow> = {
  host: "host_path",
  volume: "volume",
  model: "model_id",
};

// mountSource is the source a row states. It is read off the row's fields
// instead of stored beside them, so the payload carries only server keys.
export function mountSource(row: MountRow): MountSource {
  if (row.model_id !== undefined) return "model";
  if (row.volume && !row.host_path) return "volume";
  return "host";
}

// MountModelPicker picks a registered model for a mount row. It reads the
// chosen model by id so its name shows even when a search leaves it out.
function MountModelPicker({
  value,
  onChange,
}: {
  value?: number | null;
  onChange?: (value: number | undefined) => void;
}) {
  const { t } = useTranslation("deploy");
  const selected = usePolling(
    () => (value ? api.model(value) : Promise.resolve(undefined)),
    0,
    [value],
  );
  return (
    <ModelPicker
      value={value ?? undefined}
      onChange={(next) => onChange?.(next)}
      selected={selected.data ?? undefined}
      ariaLabel={t("containerOverrides.mountModelLabel")}
    />
  );
}
