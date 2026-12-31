import { useWatch, type UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { ComputeContainerOffers } from "../../computeContainerApi";
import { Field, FieldDescription } from "../../components/ui/field";
import { Notice } from "../../ui-kit/Notice";
import { Switch } from "../../ui-kit/Switch";
import { offerKey, type CreateValues } from "./createForm";

/** Makes the new container a privileged one, which has a node to itself. */
export default function PrivilegedField({ form, offers }: { form: UseFormReturn<CreateValues>; offers: NonNullable<ComputeContainerOffers["privileged"]> }) {
  const { t } = useTranslation("computeContainers");
  const on = useWatch({ control: form.control, name: "privileged" });
  const change = (next: boolean) => {
    form.setValue("privileged", next);
    form.setValue("model", next && offers.items.length ? offerKey(offers.items[0]) : "");
    form.setValue("node", "");
    form.setValue("gpuIndexes", []);
  };
  return (
    <div className="flex flex-col gap-2">
      <Field>
        <Switch label={t("privileged.name")} className="w-fit p-0" checked={on} disabled={!offers.host_access} aria-disabled={!offers.host_access || undefined} onCheckedChange={change} />
        <FieldDescription>
          {offers.host_access ? t("privileged.help") : <>{t("privileged.blocked")} <Link to="/settings#security" className="text-fg-brand underline underline-offset-2">{t("privileged.openSecurity")}</Link></>}
        </FieldDescription>
      </Field>
      {on && <Notice tone="warning" title={t("privileged.warning")}>{t("privileged.warningDetail")}</Notice>}
    </div>
  );
}
