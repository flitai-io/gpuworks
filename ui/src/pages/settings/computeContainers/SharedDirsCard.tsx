import { useCallback, useEffect, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { api, type Storage } from "../../../api";
import { apiErrorText } from "../../../apiError";
import { computeContainerApi, type SharedDir } from "../../../computeContainerApi";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { ConfirmPopover } from "../../../ui-kit/ConfirmPopover";
import { FormField } from "../../../ui-kit/form/FormField";
import { Notice } from "../../../ui-kit/Notice";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import { Switch } from "../../../ui-kit/Switch";
import FormDialog from "../../computeContainers/FormDialog";
import SettingsSection from "../SettingsSection";

/** Directories of a storage that users can mount in their containers. */
export default function SharedDirsCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [dirs, setDirs] = useState<SharedDir[] | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<SharedDir | "new" | null>(null);
  const read = useCallback(() => computeContainerApi.sharedDirs()
    .then(({ items }) => { setDirs(items); setError(""); }, (cause: unknown) => setError(apiErrorText(tCommon, cause))), [tCommon]);
  useEffect(() => { void read(); }, [read]);
  const remove = async (dir: SharedDir) => {
    try { await computeContainerApi.removeSharedDir(dir.id); } catch (cause) { throw new Error(apiErrorText(tCommon, cause)); }
    await read();
  };
  return (
    <SettingsSection title={t("computeContainers.shared.title")} extra={<Button onClick={() => setEditing("new")}>{t("computeContainers.shared.add")}</Button>}>
      <div className="flex flex-col gap-3" style={{ maxWidth: 720 }}>
        <span className="text-fg-muted">{t("computeContainers.shared.description")}</span>
        {error && <Notice tone="danger" role="alert" title={error} />}
        {dirs?.length === 0 && <span className="text-fg-muted">{t("computeContainers.shared.empty")}</span>}
        {dirs?.map((dir) => (
          <div key={dir.id} className="flex items-center justify-between gap-3 rounded-md border border-border px-3 py-2">
            <div className="min-w-0">
              <div className="font-medium">{dir.name}</div>
              <div className="break-all text-label text-fg-muted">{t(dir.read_only ? "computeContainers.shared.readOnlyAt" : "computeContainers.shared.writableAt", { storage: dir.storage, path: dir.path, name: dir.name })}</div>
            </div>
            <div className="flex shrink-0 gap-1">
              <Button variant="ghost" size="sm" aria-label={t("computeContainers.shared.editOne", { name: dir.name })} onClick={() => setEditing(dir)}>{t("computeContainers.shared.edit")}</Button>
              <ConfirmPopover destructive title={t("computeContainers.shared.removeTitle", { name: dir.name })} confirmText={t("computeContainers.shared.remove")} onConfirm={() => remove(dir)}
                trigger={<Button variant="ghost" size="sm" aria-label={t("computeContainers.shared.removeOne", { name: dir.name })}>{t("computeContainers.shared.remove")}</Button>} />
            </div>
          </div>
        ))}
      </div>
      {editing && <SharedDirDialog dir={editing === "new" ? null : editing} onClose={() => setEditing(null)} onDone={read} />}
    </SettingsSection>
  );
}

function SharedDirDialog({ dir, onClose, onDone }: { dir: SharedDir | null; onClose: () => void; onDone: () => Promise<void> }) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const required = { required: t("computeContainers.shared.required") };
  const form = useForm({ shouldFocusError: false, defaultValues: { name: dir?.name ?? "", storage: dir ? String(dir.storage_id) : "", path: dir?.path ?? "", readOnly: dir?.read_only ?? true } });
  const [storages, setStorages] = useState<Storage[]>([]);
  const [failure, setFailure] = useState("");
  useEffect(() => {
    let live = true;
    api.storages().then(({ items }) => { if (live) setStorages(items); }, (cause: unknown) => { if (live) setFailure(apiErrorText(tCommon, cause)); });
    return () => { live = false; };
  }, [tCommon]);
  return (
    <FormDialog title={t(dir ? "computeContainers.shared.editTitle" : "computeContainers.shared.add")} submitLabel={t("common.save")} form={form} onClose={onClose} onSubmit={async (values) => {
      const request = { name: values.name.trim(), storage_id: Number(values.storage), path: values.path.trim(), read_only: values.readOnly };
      await (dir ? computeContainerApi.updateSharedDir(dir.id, request) : computeContainerApi.createSharedDir(request));
      await onDone();
    }}>
      {failure && <Notice tone="danger" role="alert" title={failure} />}
      <FormField control={form.control} name="name" label={t("computeContainers.shared.name")} description={t("computeContainers.shared.nameHelp")} rules={required} required>
        {(binding) => <Input {...binding} />}
      </FormField>
      <FormField control={form.control} name="storage" label={t("computeContainers.shared.storage")} rules={required} required>
        {(binding) => <OptionSelect id={binding.id} aria-invalid={binding["aria-invalid"]} value={binding.value} onChange={binding.onChange} options={storages.map((storage) => ({ value: String(storage.id), label: storage.name }))} />}
      </FormField>
      <FormField control={form.control} name="path" label={t("computeContainers.shared.path")} description={t("computeContainers.shared.pathHelp")} rules={required} required>
        {(binding) => <Input {...binding} />}
      </FormField>
      <FormField control={form.control} name="readOnly" label={<span className="sr-only">{t("computeContainers.shared.readOnly")}</span>}>
        {(binding) => <Switch label={t("computeContainers.shared.readOnly")} checked={binding.value} onCheckedChange={binding.onChange} />}
      </FormField>
    </FormDialog>
  );
}
