import { useTranslation } from "react-i18next";
import { Input } from "../../../components/ui/input";
import { FormField } from "../../../ui-kit/form/FormField";
import PolicyCard, { type PolicyProps } from "./PolicyCard";
import { usePolicyForm } from "./usePolicyForm";

/** Where users may push the images they saved, so that every node can start from them. */
export default function ImageRepositoryCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const form = usePolicyForm<{ image_repository: string }>({ image_repository: policy.image_repository });
  return (
    <PolicyCard title={t("computeContainers.repository.title")} description={t("computeContainers.repository.description")} form={form}
      onSave={({ image_repository }) => save({ image_repository: image_repository.trim() })}>
      <FormField control={form.control} name="image_repository" label={t("computeContainers.repository.address")} description={t("computeContainers.repository.addressHelp")}>
        {(binding) => <Input {...binding} placeholder="registry.example.com/team/saved" />}
      </FormField>
    </PolicyCard>
  );
}
