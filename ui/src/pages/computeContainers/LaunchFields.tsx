import { useWatch, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { FormField } from "../../ui-kit/form/FormField";
import { Segmented } from "../../ui-kit/Segmented";
import type { CreateValues } from "./createForm";
import { useImageCommand } from "./useImageCommand";

/** What the container runs by itself each time it starts; SSH and the terminal work whatever is chosen. */
export default function LaunchFields({ form }: { form: UseFormReturn<CreateValues> }) {
  const { t } = useTranslation("computeContainers");
  const launch = useWatch({ control: form.control, name: "launch" });
  const image = useImageCommand(form);
  return (
    <fieldset className="m-0 flex flex-col gap-3 border-0 p-0">
      <legend className="mb-2 p-0 font-medium">{t("create.launch")}</legend>
      <div>
        <Segmented label={t("create.launch")} value={launch} onChange={(value) => form.setValue("launch", value as CreateValues["launch"])}
          options={[{ value: "none", label: t("create.launchNone") }, { value: "command", label: t("create.launchCommand") }]} />
        <p className="mt-1 text-label text-fg-muted">{t(launch === "none" ? "create.launchNoneHelp" : "create.launchProgramHelp")}</p>
      </div>
      {launch === "command" && (
        <FormField control={form.control} name="command" label={t("create.command")} description={<span role="status">{t(`create.commandFrom.${image}`)}</span>}>
          {(binding) => <AutoTextarea {...binding} maxRows={12} />}
        </FormField>
      )}
    </fieldset>
  );
}
