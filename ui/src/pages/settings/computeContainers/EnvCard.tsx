import { useFieldArray } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import PolicyCard, { type PolicyProps } from "./PolicyCard";
import { usePolicyForm } from "./usePolicyForm";

/** The environment variables every container starts with. */
export default function EnvCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const form = usePolicyForm({ env: Object.entries(policy.env).map(([name, value]) => ({ name, value })) });
  const env = useFieldArray({ control: form.control, name: "env" });
  return (
    <PolicyCard title={t("computeContainers.env.title")} description={t("computeContainers.env.description")} form={form}
      onSave={(values) => save({ env: Object.fromEntries(values.env.filter((row) => row.name.trim()).map((row) => [row.name.trim(), row.value])) })}>
      {env.fields.map((field, index) => (
        <div key={field.id} className="flex w-full flex-wrap items-center gap-2">
          <Input aria-label={t("computeContainers.env.name", { index: index + 1 })} placeholder="HTTP_PROXY" className="w-56" {...form.register(`env.${index}.name`)} />
          <Input aria-label={t("computeContainers.env.value", { index: index + 1 })} className="w-72" {...form.register(`env.${index}.value`)} />
          <Button type="button" variant="ghost" iconOnly size="sm" aria-label={t("computeContainers.env.remove", { index: index + 1 })} onClick={() => env.remove(index)}><ConsoleIcon.close size={16} aria-hidden /></Button>
        </div>
      ))}
      <Button type="button" variant="secondary" size="sm" className="self-start" leadingIcon={ConsoleIcon.add} onClick={() => env.append({ name: "", value: "" })}>{t("computeContainers.env.add")}</Button>
    </PolicyCard>
  );
}
