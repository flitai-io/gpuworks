import { useFieldArray, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { Model } from "../../api";
import type { SharedDir } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { FormField } from "../../ui-kit/form/FormField";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import type { CreateValues } from "./createForm";
import PortFields, { emptyPort } from "./PortFields";

/** Mounts, ports, environment variables and the SSH user: everything a container can do without. */
export default function ExtraFields({ form, models, sharedDirs, publicPorts }: {
  form: UseFormReturn<CreateValues>;
  models: Model[];
  sharedDirs: SharedDir[];
  publicPorts: boolean;
}) {
  const { t } = useTranslation("computeContainers");
  const ports = useFieldArray({ control: form.control, name: "ports" });
  const env = useFieldArray({ control: form.control, name: "env" });
  const groups = [
    { label: t("create.mountModels"), options: models.map((model) => ({ value: `model:${model.id}`, label: model.name })) },
    { label: t("create.mountShared"), options: sharedDirs.map((dir) => ({ value: `shared:${dir.id}`, label: dir.name })) },
  ].filter((group) => group.options.length > 0);
  const removeButton = (index: number, remove: () => void) => (
    <Button type="button" variant="ghost" iconOnly size="sm" aria-label={t("create.remove", { index: index + 1 })} onClick={remove}><ConsoleIcon.close size={16} aria-hidden /></Button>
  );

  return (
    <>
      <FormField control={form.control} name="mounts" label={t("create.mounts")} description={t("create.mountsAt")}>
        {(binding) => <MultiSelect id={binding.id} value={binding.value} onChange={binding.onChange} options={groups} />}
      </FormField>
      <fieldset className="m-0 flex flex-col items-start gap-2 border-0 p-0">
        <legend className="mb-2 p-0 font-medium">{t("create.ports")}</legend>
        {ports.fields.map((field, index) => (
          <FormField key={field.id} control={form.control} name={`ports.${index}`} label={<span className="sr-only">{`${t("create.ports")} ${index + 1}`}</span>}>
            {(binding) => <PortFields value={binding.value} onChange={binding.onChange} publicPorts={publicPorts}>{removeButton(index, () => ports.remove(index))}</PortFields>}
          </FormField>
        ))}
        <Button type="button" variant="secondary" size="sm" leadingIcon={ConsoleIcon.add} onClick={() => ports.append(emptyPort(publicPorts))}>{t("create.addPort")}</Button>
      </fieldset>
      <fieldset className="m-0 flex flex-col items-start gap-2 border-0 p-0">
        <legend className="mb-2 p-0 font-medium">{t("create.env")}</legend>
        {env.fields.map((field, index) => (
          <div key={field.id} className="flex w-full flex-wrap items-center gap-2">
            <Input aria-label={t("create.envName")} placeholder={t("create.envName")} className="w-48" {...form.register(`env.${index}.name`)} />
            <Input aria-label={t("create.envValue")} placeholder={t("create.envValue")} className="w-56" {...form.register(`env.${index}.value`)} />
            {removeButton(index, () => env.remove(index))}
          </div>
        ))}
        <Button type="button" variant="secondary" size="sm" leadingIcon={ConsoleIcon.add} onClick={() => env.append({ name: "", value: "" })}>{t("create.addEnv")}</Button>
      </fieldset>
      <FormField control={form.control} name="sshUser" label={t("create.sshUser")} description={t("create.sshUserEmpty")}>
        {(binding) => <Input {...binding} />}
      </FormField>
    </>
  );
}
