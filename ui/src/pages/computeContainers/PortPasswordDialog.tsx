import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { computeContainerApi } from "../../computeContainerApi";
import { FormField } from "../../ui-kit/form/FormField";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import FormDialog from "./FormDialog";

/** Gives a port a password, or another one. Whoever came in with the old one is asked again. */
export default function PortPasswordDialog({ id, port, onClose, onDone }: { id: string; port: number; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("computeContainers");
  const form = useForm({ shouldFocusError: false, defaultValues: { password: "" } });
  return (
    <FormDialog title={t("port.passwordTitle", { port })} submitLabel={t("port.passwordSubmit")} form={form} onClose={onClose} onSubmit={async ({ password }) => {
      await computeContainerApi.setPortVisibility(id, port, { visibility: "password", password });
      onDone();
    }}>
      <FormField control={form.control} name="password" label={t("port.password")} description={t("port.passwordHelp")} required>
        {(binding) => <PasswordInput {...binding} autoComplete="new-password" />}
      </FormField>
    </FormDialog>
  );
}
