import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Input } from "../../../components/ui/input";
import NodePicker from "../../../nodes/NodePicker";
import { FormField } from "../../../ui-kit/form/FormField";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import OpenEntriesDialog from "./OpenEntriesDialog";
import PolicyCard, { NumberField, type PolicyProps } from "./PolicyCard";
import { usePolicyForm } from "./usePolicyForm";

const CHOICES = ["none", "all", "label", "list"] as const;

/** Which nodes run compute containers, and what one person may have. Opening the first ones offers to open the ways in too. */
export default function OpenNodesCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const form = usePolicyForm({ open: policy.open, label: policy.label, nodes: policy.nodes, max_gpus: policy.max_gpus, max_compute_containers: policy.max_compute_containers });
  const [offerEntries, setOfferEntries] = useState(false);
  const open = form.watch("open");
  return (
    <>
      <PolicyCard title={t("computeContainers.nodes.title")} description={t("computeContainers.nodes.description")} form={form} onSave={async (values) => {
        const { entry_state: entry } = await save(values);
        setOfferEntries(policy.open === "none" && values.open !== "none" && !entry.from_file && !entry.ssh && !entry.http);
      }}>
        <FormField control={form.control} name="open" label={t("computeContainers.nodes.open")}>
          {(binding) => <OptionSelect id={binding.id} value={binding.value} onChange={binding.onChange} options={CHOICES.map((value) => ({ value, label: t(`computeContainers.nodes.${value}`) }))} />}
        </FormField>
        {open === "label" && (
          <FormField control={form.control} name="label" label={t("computeContainers.nodes.labelField")} description={t("computeContainers.nodes.labelHelp")}>
            {(binding) => <Input {...binding} />}
          </FormField>
        )}
        {open === "list" && (
          <FormField control={form.control} name="nodes" label={t("computeContainers.nodes.listField")}>
            {({ ref, value, onChange, ...binding }) => <NodePicker ref={ref} mode="multiple" id={binding.id} value={value} onChange={(next) => onChange(next ?? [])} />}
          </FormField>
        )}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <NumberField form={form} name="max_gpus" label={t("computeContainers.nodes.maxGpus")} description={t("computeContainers.zeroNoLimit")} />
          <NumberField form={form} name="max_compute_containers" label={t("computeContainers.nodes.maxContainers")} description={t("computeContainers.zeroNoLimit")} />
        </div>
      </PolicyCard>
      {offerEntries && <OpenEntriesDialog state={policy.entry_state} save={save} onClose={() => setOfferEntries(false)} />}
    </>
  );
}
