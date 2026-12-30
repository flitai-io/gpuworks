import { useWatch, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { Storage } from "../../api";
import type { ComputeContainerVolume } from "../../computeContainerApi";
import { Input } from "../../components/ui/input";
import { FormField } from "../../ui-kit/form/FormField";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Segmented } from "../../ui-kit/Segmented";
import type { CreateValues } from "./createForm";
import { VolumeLimitFields, type VolumeSite } from "./VolumeLimitFields";

export const storageOptions = (t: (key: "create.storageDefault", options: { name: string }) => string, storages: Storage[]) =>
  storages.map((storage) => ({ value: String(storage.id), label: storage.is_default ? t("create.storageDefault", { name: storage.name }) : storage.name }));

export default function VolumeFields({ form, site, storages, volumes }: {
  form: UseFormReturn<CreateValues>;
  site: VolumeSite;
  storages: Storage[];
  volumes: ComputeContainerVolume[];
}) {
  const { t } = useTranslation("computeContainers");
  const mode = useWatch({ control: form.control, name: "volumeMode" });
  const volumeLabel = (volume: ComputeContainerVolume) => {
    const values = { name: volume.name, storage: volume.storage };
    if (volume.state !== "active") return t("create.volumeState", { ...values, state: t(`volumes.state.${volume.state}`) });
    return t(volume.compute_container_id ? "create.volumeInUse" : "create.volumeOption", values);
  };
  return (
    <fieldset className="m-0 flex flex-col gap-3 border-0 p-0">
      <legend className="mb-2 p-0 font-medium">{t("create.volume")}</legend>
      <div>
        <Segmented label={t("create.volume")} value={mode} onChange={(value) => form.setValue("volumeMode", value as CreateValues["volumeMode"])}
          options={[{ value: "new", label: t("create.volumeNew") }, { value: "existing", label: t("create.volumeExisting") }, { value: "none", label: t("create.volumeNone") }]} />
        {mode !== "none" && <span className="ml-2 text-label text-fg-muted">{t("create.volumeAt")}</span>}
      </div>
      {mode === "existing" && (
        <FormField control={form.control} name="volumeId" label={t("create.volumeChoose")} required>
          {(binding) => <OptionSelect id={binding.id} aria-invalid={binding["aria-invalid"]} value={binding.value} onChange={binding.onChange}
            options={volumes.map((volume) => ({ value: volume.id, label: volumeLabel(volume) }))} />}
        </FormField>
      )}
      {mode === "new" && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField control={form.control} name="storageId" label={t("create.storage")} required>
            {(binding) => <OptionSelect id={binding.id} aria-invalid={binding["aria-invalid"]} value={binding.value} onChange={binding.onChange} options={storageOptions(t, storages)} />}
          </FormField>
          <FormField control={form.control} name="volumeName" label={t("create.volumeName")} description={t("create.volumeNameEmpty")}>
            {(binding) => <Input {...binding} />}
          </FormField>
          <VolumeLimitFields form={form} site={site} />
        </div>
      )}
    </fieldset>
  );
}
