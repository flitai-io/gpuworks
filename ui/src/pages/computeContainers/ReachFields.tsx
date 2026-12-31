import type { Path, UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { NetworkMode } from "../../computeContainerApi";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { FormField } from "../../ui-kit/form/FormField";
import { OptionSelect } from "../../ui-kit/OptionSelect";

/** The networks as the form edits them, one a line. */
export type ReachValues<M extends string = NetworkMode> = { mode: M; allow: string; deny: string };

/** The lines of a list typed one entry a line. */
export const lines = (text: string) => text.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);

export const NETWORK_MODES = ["open", "internet", "allowlist"] as const satisfies readonly NetworkMode[];

/** What containers reach: of the whole site in the settings, of one container in its details. */
export default function ReachFields<M extends NetworkMode, V extends ReachValues<M>>({ form, modes }: { form: UseFormReturn<V>; modes: readonly M[] }) {
  const { t } = useTranslation("computeContainers");
  const field = (name: keyof ReachValues) => name as Path<V>;
  const mode = form.watch(field("mode")) as NetworkMode;
  return (
    <>
      <FormField control={form.control} name={field("mode")} label={t("reach.mode")} description={t(`reach.help.${mode}`)}>
        {(binding) => <OptionSelect id={binding.id} value={binding.value as string} onChange={binding.onChange} options={modes.map((value) => ({ value, label: t(`reach.modes.${value}`) }))} />}
      </FormField>
      {mode !== "site" && (
        <FormField control={form.control} name={field("allow")} label={t("reach.allow")} description={t("reach.allowHelp")}>
          {(binding) => <AutoTextarea {...binding} minRows={2} maxRows={10} />}
        </FormField>
      )}
      {mode !== "site" && mode !== "allowlist" && (
        <FormField control={form.control} name={field("deny")} label={t("reach.deny")} description={t("reach.denyHelp")}>
          {(binding) => <AutoTextarea {...binding} minRows={2} maxRows={10} />}
        </FormField>
      )}
    </>
  );
}
