import type { FieldPath, FieldValues, UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { ComputeContainerOffers } from "../../computeContainerApi";
import { Switch } from "../../ui-kit/Switch";
import { FormField } from "../../ui-kit/form/FormField";
import { NumberInput } from "../../ui-kit/NumberInput";
import { GIB } from "./volumeDisplay";

export type VolumeSite = Pick<ComputeContainerOffers, "volume_limit_bytes" | "volume_hard_limit">;
/** null is the site's own way. */
export type VolumeLimitValues = { limitGiB: number | null; hardLimit: boolean | null };

/** The size of a new volume and whether it can grow over it; what is left as it was is the server's to decide. */
export const limitRequest = ({ limitGiB, hardLimit }: VolumeLimitValues) => ({
  ...(limitGiB === null ? {} : { limit_bytes: Math.round(limitGiB * GIB) }),
  ...(hardLimit === null ? {} : { hard_limit: hardLimit }),
});

/** With soft the volume cannot be one that stops at its limit. */
export function VolumeLimitFields<T extends FieldValues & VolumeLimitValues>({ form, site, soft = false }: { form: UseFormReturn<T>; site: VolumeSite; soft?: boolean }) {
  const { t } = useTranslation("computeContainers");
  const usual = site.volume_limit_bytes === 0 ? t("create.limitNone") : t("create.limitEmpty", { size: site.volume_limit_bytes / GIB });
  return (
    <>
      <FormField control={form.control} name={"limitGiB" as FieldPath<T>} label={t("create.limit")} description={soft ? `${usual}${t("create.limitSoft")}` : usual}>
        {(binding) => <NumberInput {...binding} min={0} unit="GiB" />}
      </FormField>
      {!soft && <FormField control={form.control} name={"hardLimit" as FieldPath<T>} label={<span className="sr-only">{t("create.hardLimit")}</span>} description={t("create.hardLimitHelp")}>
        {(binding) => <Switch label={t("create.hardLimit")} checked={binding.value ?? site.volume_hard_limit} onCheckedChange={binding.onChange} />}
      </FormField>}
    </>
  );
}
