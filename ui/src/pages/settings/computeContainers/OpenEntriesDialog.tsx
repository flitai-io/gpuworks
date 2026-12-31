import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import type { ComputeContainerEntryState } from "../../../computeContainerApi";
import { FormField } from "../../../ui-kit/form/FormField";
import { Switch } from "../../../ui-kit/Switch";
import FormDialog from "../../computeContainers/FormDialog";
import type { PolicyProps } from "./PolicyCard";

/** Offered when the first nodes open while nothing lets users in from outside: both ways in, at the addresses the server suggests. */
export default function OpenEntriesDialog({ state, save, onClose }: { state: ComputeContainerEntryState; save: PolicyProps["save"]; onClose: () => void }) {
  const { t } = useTranslation("settings");
  const form = useForm({ defaultValues: { ssh: true, http: true } });
  return (
    <FormDialog title={t("computeContainers.offer.title")} submitLabel={t("computeContainers.offer.submit")} form={form} onClose={onClose} onSubmit={({ ssh, http }) => save({
      entry: { ssh_listen: ssh ? [state.suggested_ssh_listen] : [], ssh_address: "", http_listen: http ? state.suggested_http_listen : "", http_address: "", tcp_listen: "", tcp_address: "" },
    })}>
      <p className="m-0 text-fg-muted">{t("computeContainers.offer.description")}</p>
      <FormField control={form.control} name="ssh" label={<span className="sr-only">{t("computeContainers.entry.ssh")}</span>}>
        {(binding) => <Switch label={t("computeContainers.offer.ssh", { address: state.suggested_ssh_listen })} checked={binding.value} onCheckedChange={binding.onChange} />}
      </FormField>
      <FormField control={form.control} name="http" label={<span className="sr-only">{t("computeContainers.entry.http")}</span>}>
        {(binding) => <Switch label={t("computeContainers.offer.http", { address: state.suggested_http_listen })} checked={binding.value} onCheckedChange={binding.onChange} />}
      </FormField>
    </FormDialog>
  );
}
