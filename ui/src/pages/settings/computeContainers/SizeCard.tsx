import { useTranslation } from "react-i18next";
import MemoryShortage from "./MemoryShortage";
import PolicyCard, { NumberField, type PolicyProps } from "./PolicyCard";
import { GIB } from "../../computeContainers/volumeDisplay";
import { usePolicyForm } from "./usePolicyForm";

/** What CPU and memory a container gets: each GPU's share, that of one without GPUs, and how much more users may ask for. */
export default function SizeCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const form = usePolicyForm<{ cpuPerGpu: number; memoryPercent: number; minMemory: number; maxPercent: number; cpuOnly: number; memoryOnly: number; reserve: number }>({
    cpuPerGpu: policy.cpu_millis_per_gpu / 1000, memoryPercent: policy.memory_percent_of_gpu, minMemory: policy.min_memory_bytes_per_gpu / GIB, maxPercent: policy.max_size_percent,
    cpuOnly: policy.cpu_only_millis / 1000, memoryOnly: policy.cpu_only_memory_bytes / GIB, reserve: policy.reserve_percent,
  });
  const cores = t("computeContainers.cores");
  return (
    <PolicyCard title={t("computeContainers.size.title")} description={t("computeContainers.size.description")} form={form} onSave={(values) => save({
      cpu_millis_per_gpu: Math.round(values.cpuPerGpu * 1000), memory_percent_of_gpu: values.memoryPercent, min_memory_bytes_per_gpu: Math.round(values.minMemory * GIB), max_size_percent: values.maxPercent,
      cpu_only_millis: Math.round(values.cpuOnly * 1000), cpu_only_memory_bytes: Math.round(values.memoryOnly * GIB), reserve_percent: values.reserve,
    })}>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <NumberField form={form} name="cpuPerGpu" label={t("computeContainers.size.cpuPerGpu")} unit={cores} />
        <NumberField form={form} name="memoryPercent" label={t("computeContainers.size.memoryPercent")} description={t("computeContainers.size.memoryPercentHelp")} unit="%" />
        <NumberField form={form} name="minMemory" label={t("computeContainers.size.minMemory")} unit="GiB" />
        <NumberField form={form} name="maxPercent" label={t("computeContainers.size.maxPercent")} description={t("computeContainers.size.maxPercentHelp")} unit="%" />
        <NumberField form={form} name="cpuOnly" label={t("computeContainers.size.cpuOnly")} unit={cores} />
        <NumberField form={form} name="memoryOnly" label={t("computeContainers.size.memoryOnly")} unit="GiB" />
        <NumberField form={form} name="reserve" label={t("computeContainers.size.reserve")} description={t("computeContainers.size.reserveHelp")} unit="%" />
      </div>
      <MemoryShortage policy={policy} />
    </PolicyCard>
  );
}
