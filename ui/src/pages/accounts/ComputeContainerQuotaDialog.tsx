import { useEffect, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { apiErrorText } from "../../apiError";
import type { ManagedUser } from "../../api";
import { computeContainerApi, type ComputeContainerQuota } from "../../computeContainerApi";
import { FormField } from "../../ui-kit/form/FormField";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Switch } from "../../ui-kit/Switch";
import FormDialog from "../computeContainers/FormDialog";

/** One account's compute container quota: the site's, or its own. Mounted while open. */
export function ComputeContainerQuotaDialog({ user, onClose, onSaved }: { user: ManagedUser; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation("accounts");
  const { t: tCommon } = useTranslation("common");
  const [quota, setQuota] = useState<ComputeContainerQuota | null>(null);
  const [error, setError] = useState("");
  const form = useForm<{ own: boolean; gpus: number; containers: number }>({ shouldFocusError: false, defaultValues: { own: false, gpus: 0, containers: 0 } });
  useEffect(() => {
    let live = true;
    computeContainerApi.quota(user.id).then((read) => {
      if (!live) return;
      setQuota(read);
      form.reset({ own: read.own, gpus: read.max_gpus, containers: read.max_compute_containers });
    }, (cause: unknown) => { if (live) setError(apiErrorText(tCommon, cause)); });
    return () => { live = false; };
  }, [user.id, form, tCommon]);
  const own = form.watch("own");
  const given = { validate: (value: number | null) => value !== null || t("quotaDialog.required") };
  return (
    <FormDialog title={t("quotaDialog.title", { username: user.username })} submitLabel={t("quotaDialog.save")} form={form} onClose={onClose} onSubmit={async (values) => {
      if (!quota) return;
      await (values.own ? computeContainerApi.setQuota(user.id, { max_gpus: values.gpus, max_compute_containers: values.containers }) : computeContainerApi.resetQuota(user.id));
      onSaved();
    }}>
      {error && <Notice tone="danger" role="alert" title={error} />}
      {quota && (
        <>
          <p className="m-0 text-fg-muted">{t("quotaDialog.used", { gpus: quota.gpus, containers: quota.compute_containers })}</p>
          <FormField control={form.control} name="own" label={<span className="sr-only">{t("quotaDialog.own")}</span>} description={t("quotaDialog.ownHelp")}>
            {(binding) => <Switch label={t("quotaDialog.own")} checked={binding.value} onCheckedChange={binding.onChange} />}
          </FormField>
          {own && (
            <div className="grid grid-cols-2 gap-4">
              <FormField control={form.control} name="gpus" label={t("quotaDialog.gpus")} description={t("quotaDialog.zero")} rules={given}>
                {(binding) => <NumberInput {...binding} min={0} />}
              </FormField>
              <FormField control={form.control} name="containers" label={t("quotaDialog.containers")} description={t("quotaDialog.zero")} rules={given}>
                {(binding) => <NumberInput {...binding} min={0} />}
              </FormField>
            </div>
          )}
        </>
      )}
    </FormDialog>
  );
}
