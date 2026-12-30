import { useWatch, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import type { ComputeContainerOffers } from "../../computeContainerApi";
import { FormField } from "../../ui-kit/form/FormField";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { resourcesText } from "./containerDisplay";
import { offerKey, type CreateValues } from "./createForm";
import SizeFields from "./SizeFields";

const AUTO = "auto";

/** No node takes a container now, with cards or without. */
function NoNodes() {
  const { t } = useTranslation("computeContainers");
  const { manifest } = useConsoleActions();
  return (
    <Notice tone="warning" title={t("create.noNodes")}>
      {manifestGrants(manifest, "compute_containers.configure")
        ? <Link to="/settings#compute-containers" className="text-fg-brand underline underline-offset-2">{t("create.openNodes")}</Link>
        : t("create.askToOpen")}
    </Notice>
  );
}

export default function GpuFields({ form, site, pickCards = true }: {
  form: UseFormReturn<CreateValues>;
  site: ComputeContainerOffers;
  /** Whether the cards themselves can be named, not only their node. */
  pickCards?: boolean;
}) {
  const { t } = useTranslation("computeContainers");
  const [model, count, node, gpuIndexes] = useWatch({ control: form.control, name: ["model", "count", "node", "gpuIndexes"] });
  const offers = site.items;
  const offer = offers.find((item) => offerKey(item) === model);
  const chosen = offer?.nodes.find((item) => item.uuid === node);
  // The node with memory for the most cards, or the one chosen.
  const byMemory = Math.max(0, ...(chosen ? [chosen] : offer?.nodes ?? []).map((item) => item.gpus_by_memory));
  const cards = count === 0 ? 0 : gpuIndexes.length || (count ?? 1);
  const place = (next: string) => { form.setValue("node", next); form.setValue("gpuIndexes", []); };

  return (
    <>
      {site.usable_nodes === 0 ? <NoNodes /> : offers.length === 0 && <Notice tone="info" title={t("create.noOffers")} />}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-[minmax(0,1fr)_9rem]">
        {count !== 0 ? (
          <FormField control={form.control} name="model" label={t("create.model")} required
            description={offer ? t("resources.perCard", { value: resourcesText(t, offer.per_gpu.cpu_millis, offer.per_gpu.memory_bytes) }) : undefined}>
            {(binding) => <OptionSelect id={binding.id} aria-invalid={binding["aria-invalid"]} aria-describedby={binding["aria-describedby"]} value={binding.value} onChange={(value) => { binding.onChange(value); place(""); }}
              options={offers.map((item) => ({ value: offerKey(item), label: t("create.modelOption", { model: item.model, free: item.free, total: item.total }) }))} />}
          </FormField>
        ) : <p className="m-0 self-end pb-2 text-fg-muted">{t("create.cpuOnly", { resources: resourcesText(t, site.cpu_only.cpu_millis, site.cpu_only.memory_bytes) })}</p>}
        <FormField control={form.control} name="count" label={t("create.count")} description={t("create.countZero")}>
          {(binding) => <NumberInput {...binding} min={0} max={offer?.max_on_one_node} precision={0}
            disabled={gpuIndexes.length > 0} value={gpuIndexes.length || binding.value} />}
        </FormField>
      </div>
      {offer && count !== 0 && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField control={form.control} name="node" label={t("create.node")}>
            {(binding) => <OptionSelect id={binding.id} value={binding.value || AUTO} onChange={(value) => place(value === AUTO ? "" : value)}
              options={[{ value: AUTO, label: t("create.nodeAuto") }, ...offer.nodes.map((item) => ({
                value: item.uuid,
                label: t("create.nodeOption", { name: item.name, free: item.gpus.filter((gpu) => gpu.free).length }),
              }))]} />}
          </FormField>
          {chosen && pickCards && (
            <FormField control={form.control} name="gpuIndexes" label={t("create.gpus")}>
              {(binding) => <MultiSelect id={binding.id} value={binding.value} onChange={binding.onChange} placeholder={t("create.gpusAuto")}
                options={chosen.gpus.map((gpu) => ({ value: String(gpu.index), label: t(gpu.free ? "create.gpuFree" : "create.gpuBusy", { index: gpu.index }) }))} />}
            </FormField>
          )}
        </div>
      )}
      {offer && cards > byMemory && <Notice tone="warning" title={t("create.shortOfMemory", { count: byMemory })} />}
      {(cards === 0 || offer) && (
        <SizeFields form={form} count={Math.max(1, cards)}
          normal={cards === 0 || !offer ? site.cpu_only : offer.per_gpu} most={cards === 0 || !offer ? site.max_cpu_only : offer.max_per_gpu} />
      )}
    </>
  );
}
