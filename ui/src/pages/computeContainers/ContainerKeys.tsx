import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type ComputeContainer, type SSHKey } from "../../computeContainerApi";
import { apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { FormField } from "../../ui-kit/form/FormField";
import { message } from "../../ui-kit/feedback";
import FormDialog from "./FormDialog";
import { SSHKeySelect } from "./SSHKeySelect";

/** The keys that open the container over SSH; everybody changes their own. */
export default function ContainerKeys({ container, onChanged }: { container: ComputeContainer; onChanged: () => void }) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const [own, setOwn] = useState<SSHKey[] | null>(null);
  const [reading, setReading] = useState(false);
  const edit = async () => {
    setReading(true);
    try {
      setOwn((await computeContainerApi.sshKeys()).items);
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setReading(false);
    }
  };
  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-center justify-between gap-2">
        <span className="text-label text-fg-muted">{t("drawer.sshKeys")}</span>
        {container.actions.includes("edit_ssh_keys") && <Button variant="secondary" size="sm" loading={reading} onClick={() => void edit()}>{t("drawer.editKeys")}</Button>}
      </div>
      {container.ssh_keys.length === 0
        ? <p className="text-fg-muted">{t("drawer.noKeys")}</p>
        : (
          <ul aria-label={t("drawer.sshKeys")} className="m-0 flex list-none flex-col gap-1 p-0">
            {container.ssh_keys.map((key) => (
              <li key={key.id} className="min-w-0 break-words">
                {t("drawer.keyOf", { name: key.name, owner: key.owner })}
                <code className="ml-2 text-label text-fg-muted">{key.fingerprint}</code>
              </li>
            ))}
          </ul>
        )}
      {own && <EditKeysDialog container={container} keys={own} onClose={() => setOwn(null)} onDone={onChanged} />}
    </div>
  );
}

function EditKeysDialog({ container, keys, onClose, onDone }: { container: ComputeContainer; keys: SSHKey[]; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("computeContainers");
  const [own, setOwn] = useState(keys);
  const given = keys.filter((key) => container.ssh_keys.some((item) => item.id === key.id)).map((key) => String(key.id));
  const form = useForm<{ ids: string[] }>({ shouldFocusError: false, defaultValues: { ids: given } });
  return (
    <FormDialog title={t("drawer.editKeys")} submitLabel={t("drawer.saveKeys")} form={form} onClose={onClose} onSubmit={async ({ ids }) => {
      await computeContainerApi.setSSHKeys(container.id, ids.map(Number));
      message.success(t("drawer.keysSaved"));
      onDone();
    }}>
      <FormField control={form.control} name="ids" label={t("keys.own")} description={t("drawer.keysHelp")}>
        {(binding) => <SSHKeySelect {...binding} keys={own} onAdded={(key) => setOwn((held) => [...held, key])} />}
      </FormField>
    </FormDialog>
  );
}
