import { useForm } from "react-hook-form";
import { z } from "zod";
import { zodResolver } from "@hookform/resolvers/zod";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type SSHKey } from "../../computeContainerApi";
import { Input } from "../../components/ui/input";
import { Textarea } from "../../components/ui/textarea";
import { FormField } from "../../ui-kit/form/FormField";
import FormDialog from "./FormDialog";

/** Registers a public key with the account. */
export default function AddKeyDialog({ onClose, onDone }: { onClose: () => void; onDone: (key: SSHKey) => void }) {
  const { t } = useTranslation("computeContainers");
  const schema = z.object({ name: z.string(), publicKey: z.string().trim().min(1, t("keys.publicKeyRequired")) });
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), shouldFocusError: false, defaultValues: { name: "", publicKey: "" } });
  return (
    <FormDialog title={t("keys.add")} submitLabel={t("keys.add")} form={form} onClose={onClose} onSubmit={async ({ name, publicKey }) => {
      onDone(await computeContainerApi.addSSHKey({ ...(name.trim() ? { name: name.trim() } : {}), public_key: publicKey }));
    }}>
      <FormField control={form.control} name="publicKey" label={t("keys.publicKey")} description={t("keys.publicKeyPaste")} required>
        {(binding) => <Textarea {...binding} rows={4} autoFocus />}
      </FormField>
      <FormField control={form.control} name="name" label={t("keys.name")} description={t("keys.nameEmpty")}>
        {(binding) => <Input {...binding} />}
      </FormField>
    </FormDialog>
  );
}
