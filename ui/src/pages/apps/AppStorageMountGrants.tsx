import { useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Storage } from "../../api";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { Switch } from "../../components/ui/switch";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Spinner } from "../../ui-kit/Spinner";
import { APIError } from "../../apiError";
import type { AppStorageMountGrant, AppStorageMountProblems } from "../../appsApi";
import { storageTypeLabel } from "../../storageDisplay";
import { appErrorText } from "./appDisplay";

/** The app capability whose workspaces mount storage paths (ADR 0153). */
export const WORKSPACES_CAPABILITY = "platform.workspaces";

/** A row being edited: storage 0 is none chosen yet. */
export type StorageMountRow = AppStorageMountGrant;

/**
 * AppStorageMountGrants edits the storage paths an app's workspaces may
 * mount: rows of a storage (from the console's storage list), a path prefix
 * within it (empty for the whole storage) and whether the mount is read-only.
 * Nothing is checked here, not even a row without a storage: rows are sent
 * as they are, and the server checks every one before it writes anything.
 * Its refusal (APP_STORAGE_GRANT_INVALID, refused) names each field at
 * fault by row and field, and each message shows under the field it is
 * about, with a summary above the rows.
 */
export default function AppStorageMountGrants({ rows, onChange, disabled, refused }: {
  rows: StorageMountRow[];
  onChange: (rows: StorageMountRow[]) => void;
  disabled?: boolean;
  refused?: AppStorageMountProblems | null;
}) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const headingID = useId();
  const fieldID = useId();
  const [storages, setStorages] = useState<Storage[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  useEffect(() => {
    let live = true;
    api.storages().then((list) => { if (live) setStorages(list.items ?? []); })
      .catch((cause) => { if (live) setLoadError(appErrorText(t, cause)); });
    return () => { live = false; };
  }, [t]);

  const set = (index: number, change: Partial<StorageMountRow>) =>
    onChange(rows.map((row, i) => (i === index ? { ...row, ...change } : row)));
  const remove = (index: number) => onChange(rows.filter((_, i) => i !== index));
  const add = () => onChange([...rows, { storage_id: 0, path_prefix: "", read_only: false }]);
  // The server's messages about row index's field, as the reader reads them.
  const problemsAt = (index: number, field: string) => (refused?.problems ?? [])
    .filter((problem) => Number(problem.params?.row) === index + 1 && problem.params?.field === field)
    .map((problem) => appErrorText(t, new APIError(problem.code, problem.params, problem.message, refused?.error.status ?? 400)));
  const options = (storages ?? []).map((storage) => ({ value: String(storage.id), label: `${storage.name} · ${storageTypeLabel(tCommon, storage.type)}` }));
  // A granted storage the list no longer holds still shows, by its id.
  const optionsFor = (id: number) => (id === 0 || options.some((option) => option.value === String(id))
    ? options
    : [...options, { value: String(id), label: t("storageMounts.unknownStorage", { id }) }]);

  return (
    <section aria-labelledby={headingID} className="flex flex-col gap-2">
      <div className="flex flex-col gap-0.5">
        <span id={headingID} className="font-medium">{t("storageMounts.title")}</span>
        <span className="text-label text-fg-muted">{t("storageMounts.hint")}</span>
      </div>
      {refused && (
        <Notice tone="danger" role="alert" title={t("storageMounts.refused")}>
          {refused.problems.length > 0 ? t("storageMounts.refusedRows", { count: refused.problems.length }) : appErrorText(t, refused.error)}
        </Notice>
      )}
      {loadError && <Notice tone="danger" role="alert" title={t("storageMounts.loadFailed")}>{loadError}</Notice>}
      {!storages && !loadError ? (
        <Spinner label={t("storageMounts.loading")} />
      ) : (
        <>
          {rows.length === 0 && <p className="text-fg-muted">{t("storageMounts.none")}</p>}
          <ul className="flex flex-col gap-2" aria-label={t("storageMounts.title")}>
            {rows.map((row, index) => {
              const n = index + 1;
              const storageProblems = problemsAt(index, "storage_id");
              const prefixProblems = problemsAt(index, "path_prefix");
              const storageID = `${fieldID}-${index}-storage`;
              const prefixID = `${fieldID}-${index}-prefix`;
              return (
                <li key={index} className="flex flex-wrap items-center gap-2">
                  <div className="w-48 min-w-0">
                    <OptionSelect aria-label={t("storageMounts.storage", { n })} value={row.storage_id ? String(row.storage_id) : undefined}
                      aria-invalid={storageProblems.length > 0 || undefined} aria-describedby={storageProblems.length > 0 ? storageID : undefined}
                      placeholder={t("storageMounts.storagePlaceholder")} disabled={disabled}
                      options={optionsFor(row.storage_id)} onChange={(value) => set(index, { storage_id: Number(value) || 0 })} />
                  </div>
                  <Input className="min-w-0 flex-1" aria-label={t("storageMounts.pathPrefix", { n })} value={row.path_prefix}
                    aria-invalid={prefixProblems.length > 0 || undefined} aria-describedby={prefixProblems.length > 0 ? prefixID : undefined}
                    placeholder={t("storageMounts.pathPlaceholder")} disabled={disabled}
                    onChange={(event) => set(index, { path_prefix: event.target.value })} />
                  <Switch label={t("storageMounts.readOnly")} checked={row.read_only} disabled={disabled}
                    onCheckedChange={(checked) => set(index, { read_only: checked })} />
                  <Button variant="ghost" size="sm" disabled={disabled} aria-label={t("storageMounts.remove", { n })} onClick={() => remove(index)}>
                    {tCommon("actions.remove")}
                  </Button>
                  {storageProblems.length > 0 && <p id={storageID} className="basis-full text-label text-fg-danger">{storageProblems.join(" ")}</p>}
                  {prefixProblems.length > 0 && <p id={prefixID} className="basis-full text-label text-fg-danger">{prefixProblems.join(" ")}</p>}
                </li>
              );
            })}
          </ul>
          <Button variant="secondary" size="sm" className="self-start" disabled={disabled} onClick={add}>{t("storageMounts.add")}</Button>
        </>
      )}
    </section>
  );
}

/** Whether an app's server-derived permissions include workspaces, which storage mount grants are for. */
export function hasWorkspaces(capabilities: { name: string }[] | undefined): boolean {
  return (capabilities ?? []).some((capability) => capability.name === WORKSPACES_CAPABILITY);
}
