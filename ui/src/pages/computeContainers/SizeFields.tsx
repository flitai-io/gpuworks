import type { UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { ComputeContainerSize } from "../../computeContainerApi";
import { FormField } from "../../ui-kit/form/FormField";
import { NumberInput } from "../../ui-kit/NumberInput";
import { cpuCores } from "./containerDisplay";
import type { CreateValues } from "./createForm";
import { GIB } from "./volumeDisplay";

/** CPU and memory of a container of count parts of the size normal; left empty they are the site's own. */
export default function SizeFields({ form, count, normal, most }: { form: UseFormReturn<CreateValues>; count: number; normal: ComputeContainerSize; most: ComputeContainerSize }) {
  const { t } = useTranslation("computeContainers");
  const cores = (size: ComputeContainerSize) => cpuCores(size.cpu_millis * count);
  const memory = (size: ComputeContainerSize) => Math.floor((size.memory_bytes * count) / GIB);
  return (
    <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
      <FormField control={form.control} name="cpuCores" label={t("create.cpu")} description={t("create.sizeRule", { normal: cores(normal), most: cores(most) })}>
        {(binding) => <NumberInput {...binding} min={0.1} unit={t("create.cores")} placeholder={String(cores(normal))} />}
      </FormField>
      <FormField control={form.control} name="memoryGiB" label={t("create.memory")} description={t("create.sizeRule", { normal: memory(normal), most: memory(most) })}>
        {(binding) => <NumberInput {...binding} min={0.5} unit="GiB" placeholder={String(memory(normal))} />}
      </FormField>
    </div>
  );
}
