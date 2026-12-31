import { useWatch, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { ComputeContainerOffer } from "../../computeContainerApi";
import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import { FormField } from "../../ui-kit/form/FormField";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { offerKey, type CreateValues } from "./createForm";

const AUTO = "auto";

/** Which node a privileged container gets, all of it. */
export default function MachineFields({ form, items, usable }: { form: UseFormReturn<CreateValues>; items: ComputeContainerOffer[]; usable: number }) {
  const { t } = useTranslation("computeContainers");
  const [model, node] = useWatch({ control: form.control, name: ["model", "node"] });
  if (usable === 0) {
    return (
      <Notice tone="warning" title={t("privileged.noNodes")}>
        <Link to="/settings#compute-container-privileged" className="text-fg-brand underline underline-offset-2">{t("privileged.allowNodes")}</Link>
      </Notice>
    );
  }
  if (items.length === 0) return <Notice tone="info" title={t("privileged.noGpus")} />;
  const offer = items.find((item) => offerKey(item) === model);
  const nodes = offer?.nodes ?? [];
  const counts = new Set((node ? nodes.filter((item) => item.uuid === node) : nodes).map((item) => item.gpus.length));
  return (
    <>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-[minmax(0,1fr)_9rem]">
        <FormField control={form.control} name="model" label={t("create.model")} required>
          {(binding) => <OptionSelect id={binding.id} value={binding.value} onChange={(value) => { binding.onChange(value); form.setValue("node", ""); }}
            options={items.map((item) => ({ value: offerKey(item), label: t("create.modelOption", { model: item.model, free: item.free, total: item.total }) }))} />}
        </FormField>
        <Field>
          <FieldLabel htmlFor="machine-gpus">{t("create.count")}</FieldLabel>
          <NumberInput id="machine-gpus" disabled value={counts.size === 1 ? [...counts][0] : null} />
          <FieldDescription>{t("privileged.whole")}</FieldDescription>
        </Field>
      </div>
      <FormField control={form.control} name="node" label={t("create.node")}>
        {(binding) => <OptionSelect id={binding.id} value={binding.value || AUTO} onChange={(value) => binding.onChange(value === AUTO ? "" : value)}
          options={[{ value: AUTO, label: t("create.nodeAuto") }, ...nodes.map((item) => ({
            value: item.uuid, label: t("create.nodeOption", { name: item.name, free: item.gpus.filter((gpu) => gpu.free).length }),
          }))]} />}
      </FormField>
    </>
  );
}
