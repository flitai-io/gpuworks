import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Combobox, ComboboxInput, ComboboxContent, ComboboxEmpty, ComboboxList, ComboboxItem } from "../../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "../../ui-kit/comboboxKeys";
import { useDisabled } from "../../ui-kit/DisabledScope";
import { useState } from "react";
import { Tooltip } from "../../components/ui/tooltip";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Input } from "../../components/ui/input";
import { Alert } from "../../pages/DeploymentControls";
import { Button } from "../../components/ui/button";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { useDeployFormInstance, useDeployWatch, DeployField } from "../../ui-kit/form/DeployForm";
import { useTranslation } from "react-i18next";
import type {
  EngineProfile,
  ImageCatalogEntry,
  ImageSeries,
  Model,
  Node,
  ProductWarning,
} from "../../api";
import { localizedText } from "../../i18n/localizedText";
import { type ImageSelectionMode } from "./deployHelpers";
import { warningText } from "./deployWarnings";
import ContainerOverridesEditor from "./ContainerOverridesEditor";
import { effectiveShmDefaultBytes } from "./shmDefault";


type Props = {
  engines: { data?: EngineProfile[] | null; loading: boolean };
  // The cluster default the start timeout field shows while it is empty.
  startTimeoutDefaultSec?: number;
  // The /dev/shm size the selected template spec states (shm_bytes), if any.
  templateShmBytes?: number;
  models: { data?: Model[] | null };
  imageMode: ImageSelectionMode;
  inferenceSeries: ImageSeries[];
  imageSeriesLoading: boolean;
  selectedSeriesID?: number;
  catalogVersions: ImageCatalogEntry[];
  selectedImage?: string;
  autoResolutionText: string;
  selectedModel?: Model;
  chosenCatalogImage?: ImageCatalogEntry;
  runtimeSeries?: ImageSeries;
  compatibilityWarnings: ProductWarning[];
  onlineNodes: Node[];
};

export default function DeployImageFields({
  engines,
  startTimeoutDefaultSec,
  templateShmBytes,
  imageMode,
  inferenceSeries,
  imageSeriesLoading,
  selectedSeriesID,
  catalogVersions,
  selectedImage,
  autoResolutionText,
  chosenCatalogImage,
  compatibilityWarnings,
  runtimeSeries,
}: Omit<Props, "models" | "onlineNodes">) {
  const { t, i18n } = useTranslation("deploy");
  const language = i18n.resolvedLanguage || i18n.language;
  const form = useDeployFormInstance();
  // One subscription for both: neither field need be mounted here.
  const watched = useDeployWatch(
    (values: { engine?: string; command_mode?: string }) => ({
      engine: values.engine,
      commandMode: values.command_mode,
    }),
    { form, preserve: true },
  );
  const watchedEngine = watched?.engine;
  const commandMode = watched?.commandMode;
  const addCommonArg = (flag: string, value?: string) => {
    const token = [flag, value].filter(Boolean).join(" ");
    const current = String(form.getFieldValue("extra_args") || "").trim();
    if (!token || current.split(/\s+/).includes(flag)) return;
    form.setFieldsValue({
      extra_args: current ? `${current} ${token}` : token,
    });
  };
  const addCommonEnv = (key: string, value?: string) => {
    const current = form.getFieldValue("container_env_rows");
    const rows = Array.isArray(current) ? current : [];
    if (rows.some((row: { key?: string }) => row?.key === key)) return;
    form.setFieldsValue({
      container_env_rows: [...rows, { key, value: value || "" }],
    });
  };
  const commonArgSpec = (flag: string) =>
    engines.data
      ?.find((engine) => engine.name === watchedEngine)
      ?.param_specs?.find((spec) => spec.flag === flag);
  return (
    <div className="grid grid-cols-24 gap-x-4 gap-y-4">
      <div className="min-w-0 col-span-12">
        <DeployField label={t("image.selection")} name="image_mode">
          {fieldProps => <OptionSelect {...fieldProps} options={[
              { value: "auto", label: t("image.mode.auto") },
              { value: "catalog", label: t("image.mode.catalog") },
              { value: "custom", label: t("image.mode.custom") },
            ]} />}
        </DeployField>
      </div>
      {imageMode === "catalog" && (
        <>
          <div className="min-w-0 col-span-12">
            <DeployField
              label={t("image.series")}
              name="image_series_id"
              normalize={value => Number(value)}
              rules={[{ required: true, message: t("image.seriesRequired") }]}
            >
              {fieldProps => <OptionSelect {...fieldProps} placeholder={t("image.seriesPlaceholder")} options={inferenceSeries.map((series) => ({
                  value: String(series.id),
                  label: `${series.name} · ${series.framework || t("image.frameworkUndeclared")}`,
                }))} aria-busy={imageSeriesLoading}
                prefix={imageSeriesLoading && <ConsoleIcon.refresh aria-hidden className="size-4 motion-safe:animate-spin" />} />}
            </DeployField>
          </div>
          <div className="min-w-0 col-span-12">
            <DeployField
              label={t("image.version")}
              name="image_version_id"
              rules={[{ required: true, message: t("image.versionRequired") }]}
            >
              <VersionPicker disabled={!selectedSeriesID} versions={catalogVersions} />
            </DeployField>
          </div>
        </>
      )}
      <div className="min-w-0 col-span-12">
        <DeployField
          label={t("image.customRef")}
          name="image"
          extra={
            selectedImage ? t("catalog.imageUnverified") : autoResolutionText
          }
        >
          <Input placeholder="registry.example/team/image:v1" />
        </DeployField>
      </div>
      {imageMode === "catalog" && chosenCatalogImage && (
        <div className="min-w-0 col-span-24">
          <Alert type={compatibilityWarnings.length > 0 ? "warning" : "info"} showIcon message={t("image.manualSelection", {
              image: chosenCatalogImage.image_ref,
            })} description={
              compatibilityWarnings.length > 0
                ? compatibilityWarnings
                    .map((warning) => warningText(t, warning))
                    .join("; ")
                : t("image.compatibilityHelp")
            } />
        </div>
      )}
      {(imageMode !== "catalog" || chosenCatalogImage) && (
        <>
          <div className="min-w-0 col-span-24">
            <div style={{ width: "100%" }} className="inline-flex flex-col gap-[4px]">
              <strong>{t("workbench.runtime.title")}</strong>
              <span className="mb-3 text-fg-muted">{t("workbench.runtime.description")}</span>
              <ContainerOverridesEditor
                shmDefaultBytes={effectiveShmDefaultBytes(
                  engines.data?.find((engine) => engine.name === watchedEngine)
                    ?.shm_bytes,
                  templateShmBytes,
                )}
                startTimeoutDefaultSec={startTimeoutDefaultSec}
              />
            </div>
          </div>
          <div className="min-w-0 col-span-24">
            <Accordion type="multiple"><AccordionItem value="runspec">
          <AccordionTrigger>{t("catalog.launchOverrides")}</AccordionTrigger>
          <AccordionContent>
                    <>
                      <div className="grid grid-cols-24 gap-x-3 gap-y-4">
                        <div className="min-w-0 col-span-8">
                          <DeployField
                            label={t("image.commandMode")}
                            name="command_mode"
                            extra={t("image.commandModeHelp")}
                          >
                            {fieldProps => <OptionSelect {...fieldProps} options={[
                                {
                                  value: "engine",
                                  label: t("image.commandModeOption.engine"),
                                },
                                {
                                  value: "image-entry",
                                  label: t(
                                    "image.commandModeOption.imageEntry",
                                  ),
                                },
                                {
                                  value: "manual",
                                  label: t("image.commandModeOption.manual"),
                                },
                              ]} />}
                          </DeployField>
                        </div>
                        <div className="min-w-0 col-span-8">
                          <DeployField
                            label={t("image.modelMount")}
                            name="container_model_mount_path"
                          >
                            <Input placeholder={t("image.modelMountPlaceholder")} />
                          </DeployField>
                        </div>
                        {runtimeSeries &&
                        (runtimeSeries.common_args?.length ||
                          runtimeSeries.common_env?.length) ? (
                          <div className="min-w-0 col-span-24">
                            <div style={{ width: "100%" }} className="inline-flex flex-col gap-[4px]">
                              {!!runtimeSeries.common_args?.length && (
                                <span className="inline-flex items-center flex-wrap gap-2">
                                  <span className="text-fg-muted">
                                    {t("image.commonArgs")}
                                  </span>
                                  {runtimeSeries.common_args.map((item) => {
                                    const spec = commonArgSpec(item.flag);
                                    const label =
                                      localizedText(spec?.label, language) ||
                                      item.flag;
                                    const title = [
                                      localizedText(spec?.help, language),
                                      spec?.flag && spec.flag !== item.flag
                                        ? spec.flag
                                        : "",
                                    ]
                                      .filter(Boolean)
                                      .join(" · ");
                                    return (
                                      <Tooltip
                                        key={`${item.flag}:${item.value || ""}`}
                                        content={title}
                                      >
                                        <Button size="sm" onClick={() =>
                                            addCommonArg(item.flag, item.value)
                                          } variant="tertiary">
                                          {[label, item.value]
                                            .filter(Boolean)
                                            .join(" ")}
                                        </Button>
                                      </Tooltip>
                                    );
                                  })}
                                </span>
                              )}
                              {!!runtimeSeries.common_env?.length && (
                                <span className="inline-flex items-center flex-wrap gap-2">
                                  <span className="text-fg-muted">
                                    {t("image.commonEnv")}
                                  </span>
                                  {runtimeSeries.common_env.map((item) => (
                                    <Button key={`${item.key}:${item.value || ""}`} size="sm" onClick={() =>
                                        addCommonEnv(item.key, item.value)
                                      } variant="tertiary">
                                      {item.key}
                                      {item.value ? `=${item.value}` : ""}
                                    </Button>
                                  ))}
                                </span>
                              )}
                            </div>
                          </div>
                        ) : null}
                        <div className="min-w-0 col-span-12">
                          <DeployField
                            label={t("image.entrypointOverride")}
                            name="container_entrypoint"
                          >
                            <Input placeholder={t("image.inheritImage")} />
                          </DeployField>
                        </div>
                        <div className="min-w-0 col-span-12">
                          {/* A manual command is a multi-line script; a
                              single-line input bound to it would drop its
                              newlines on the first keystroke, so in manual
                              mode this control is unbound and read-only. */}
                          <DeployField
                            key={commandMode === "manual" ? "manual" : "argv"}
                            label={t("image.cmdOverride")}
                            name={
                              commandMode === "manual"
                                ? undefined
                                : "container_cmd"
                            }
                            extra={
                              commandMode === "manual"
                                ? t("image.cmdOverrideManualHelp")
                                : undefined
                            }
                          >
                            <Input disabled={commandMode === "manual"} aria-label={t("image.cmdOverride")} placeholder={t(
                                commandMode === "manual"
                                  ? "image.cmdOverrideManual"
                                  : "image.inheritImage",
                              )} />
                          </DeployField>
                        </div>
                      </div>
                      <span className="text-fg-muted">
                        {t("catalog.launchOverridesHelp")}
                      </span>
                    </>
                  </AccordionContent>
        </AccordionItem></Accordion>
          </div>
        </>
      )}
      {imageMode === "custom" && selectedImage && (
        <div className="min-w-0 col-span-24">
          <Alert
            type="warning"
            showIcon
            message={t("image.customImage", { image: selectedImage })}
            description={t("image.customImageDescription")}
          />
        </div>
      )}
    </div>
  );
}

function VersionPicker({ versions, disabled, value, onChange, ...input }: {
  versions: ImageCatalogEntry[];
  disabled: boolean;
  value?: number;
  onChange?: (value?: number) => void;
  id?: string;
}) {
  const { t } = useTranslation("deploy");
  const locked = useDisabled(disabled);
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  if (locked && (open || query)) {
    setOpen(false);
    setQuery("");
  }
  const options = versions.map(image => ({
    value: image.id,
    label: `${image.engine_version ? `v${image.engine_version}` : t("image.engineVersionUndeclared")} · ${image.framework || "framework"} ${image.framework_version || "?"} · ${image.arch || "multi"}`,
  }));
  const label = (id: number) => options.find(option => option.value === id)?.label ?? String(id);
  const matches = options.filter(option => option.label.toLowerCase().includes(query.toLowerCase()));
  return <Combobox<number>
    autoHighlight
    value={value ?? null}
    items={matches.map(option => option.value)}
    filter={null}
    inputValue={query}
    onInputValueChange={(text, details) => {
      if (details.reason === "input-change") setQuery(text);
    }}
    open={open}
    onOpenChange={next => {
      setOpen(next && !locked);
      if (!next) setQuery("");
    }}
    disabled={locked}
    onValueChange={next => { if (next != null) onChange?.(next); }}
    itemToStringLabel={label}
  >
    <ComboboxInput
      {...input}
      disabled={locked}
      placeholder={value == null ? t("image.versionPlaceholder") : label(value)}
      triggerAriaLabel={t("common:picker.open")}
      onKeyDown={event => {
        if (event.key === "Tab") return selectOnTab(event);
        keepChoiceOnEscape(event);
        if (event.key === "Enter" && (event.nativeEvent.isComposing || event.keyCode === 229 || !matches.length)) {
          event.preventBaseUIHandler();
          event.preventDefault();
        }
      }}
    />
    <ComboboxContent>
      <ComboboxEmpty>{t("common:dataTable.empty")}</ComboboxEmpty>
      <ComboboxList>{(id: number) => <ComboboxItem key={id} value={id}>{label(id)}</ComboboxItem>}</ComboboxList>
    </ComboboxContent>
  </Combobox>;
}
