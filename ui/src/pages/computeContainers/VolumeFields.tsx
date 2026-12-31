import { useWatch, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { Storage } from "../../api";
import type { ComputeContainerVolume } from "../../computeContainerApi";
import { Input } from "../../components/ui/input";
import { FormField } from "../../ui-kit/form/FormField";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { isNewVolume, type CreateValues } from "./createForm";
import { VolumeLimitFields, type VolumeSite } from "./VolumeLimitFields";

export const storageOptions = (t: (key: "create.storageDefault", options: { name: string }) => string, storages: Storage[]) =>
  storages.map((storage) => ({ value: String(storage.id), label: storage.is_default ? t("create.storageDefault", { name: storage.name }) : storage.name }));

/** With several, the volume is for containers on different machines: one they share, or one on each. */
export default function VolumeFields({ form, site, storages, volumes, several = false }: {
  form: UseFormReturn<CreateValues>;
  site: VolumeSite;
  storages: Storage[];
  volumes: ComputeContainerVolume[];
  several?: boolean;
}) {
  const { t } = useTranslation("computeContainers");
  const mode = useWatch({ control: form.control, name: "volumeMode" });
  const storagesFor = (chosen: CreateValues["volumeMode"]) => (several ? storages.filter((storage) => storage.shared === (chosen === "new")) : storages);
  const change = (next: CreateValues["volumeMode"]) => {
    form.setValue("volumeMode", next);
    if (several) form.setValue("hardLimit", null); // one for all cannot have it, and says nothing of it
    const offered = storagesFor(next);
    if (!isNewVolume(next) || offered.some((storage) => String(storage.id) === form.getValues("storageId"))) return;
    const first = offered.find((storage) => storage.is_default) ?? (offered.length === 1 ? offered[0] : undefined);
    form.setValue("storageId", first ? String(first.id) : "");
  };
  const modes = several
    ? [{ value: "new", label: t("create.volumeNewShared") }, { value: "existing", label: t("create.volumeExistingShared") }, { value: "own", label: t("create.volumeOwn") }]
    : [{ value: "new", label: t("create.volumeNew") }, { value: "existing", label: t("create.volumeExisting") }, { value: "none", label: t("create.volumeNone") }];
  const mountable = several ? volumes.filter((volume) => volume.together) : volumes;
  const volumeLabel = (volume: ComputeContainerVolume) => {
    const values = { name: volume.name, storage: volume.storage };
    if (volume.state !== "active") return t("create.volumeState", { ...values, state: t(`volumes.state.${volume.state}`) });
    return t(volume.compute_container_id ? "create.volumeInUse" : "create.volumeOption", values);
  };
  return (
    <fieldset className="m-0 flex flex-col gap-3 border-0 p-0">
      <legend className="mb-2 p-0 font-medium">{t("create.volume")}</legend>
      <div>
        <Segmented label={t("create.volume")} value={mode} onChange={(value) => change(value as CreateValues["volumeMode"])} options={modes} />
        {mode !== "none" && <span className="ml-2 text-label text-fg-muted">{t("create.volumeAt")}</span>}
      </div>
      {mode === "existing" && (
        <FormField control={form.control} name="volumeId" label={t("create.volumeChoose")} required>
          {(binding) => <OptionSelect id={binding.id} aria-invalid={binding["aria-invalid"]} value={binding.value} onChange={binding.onChange}
            options={mountable.map((volume) => ({ value: volume.id, label: volumeLabel(volume) }))} />}
        </FormField>
      )}
      {isNewVolume(mode) && storagesFor(mode).length === 0 && <Notice tone="info" title={t(mode === "new" ? "create.noShared" : "create.noOwn")} />}
      {isNewVolume(mode) && storagesFor(mode).length > 0 && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField control={form.control} name="storageId" label={t("create.storage")} required>
            {(binding) => <OptionSelect id={binding.id} aria-invalid={binding["aria-invalid"]} value={binding.value} onChange={binding.onChange} options={storageOptions(t, storagesFor(mode))} />}
          </FormField>
          <FormField control={form.control} name="volumeName" label={t("create.volumeName")} description={t(several && mode === "own" ? "create.volumeNameEach" : several ? "create.volumeNameGroup" : "create.volumeNameEmpty")}>
            {(binding) => <Input {...binding} />}
          </FormField>
          <VolumeLimitFields form={form} site={site} soft={several && mode === "new"} />
        </div>
      )}
    </fieldset>
  );
}
