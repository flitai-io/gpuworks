import { TableAction } from "@/components/resourceTable/TableAction";
import type { ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { DisabledReason } from "../../ui-kit/DisabledReason";
import { storageFileDownloadURL } from "../../api";
import type { Storage, StorageDownloadFormat, StorageFileItem } from "../../storageTypes";
import { itemReadonlyReason, startDownload } from "./storageBrowse";

/** One entry's actions: download (a directory as .zip, or .tar.gz on request), rename, delete. */
export default function StorageBrowseActions({ storage, node, item, onRename, onDelete }: {
  storage: Storage;
  node?: string;
  item: StorageFileItem;
  onRename: (item: StorageFileItem) => void;
  onDelete: (item: StorageFileItem) => Promise<void>;
}) {
  const { t } = useTranslation("storage");
  const reason = itemReadonlyReason(storage, item);
  const reasonText = reason ? t(`browse.readonly.${reason}`, { name: item.name }) : null;
  const url = (format?: StorageDownloadFormat) => storageFileDownloadURL(storage.id, node, item.path, format);
  const downloadLabel = t("browse.download", { name: item.name });

  let download: ReactElement;
  if (item.symlink) {
    download = (
      <DisabledReason reason={t("browse.symlinkHint")}>
        <TableAction icon="download" label={downloadLabel} />
      </DisabledReason>
    );
  } else if (item.dir) {
    download = (
      <span className="inline-flex items-center">
        <TableAction icon="download" label={downloadLabel} hint={t("browse.downloadZip")} href={url("zip")} download />
        <DropdownMenu>
          <DropdownTrigger render={<TableAction icon="chevronDown" label={t("browse.downloadFormats", { name: item.name })} />} />
          <DropdownContent align="end">
            <MenuItem index={0} label={t("browse.downloadZip")} onSelect={() => startDownload(url("zip"))} />
            <MenuItem index={1} label={t("browse.downloadTarGz")} onSelect={() => startDownload(url("tar.gz"))} />
          </DropdownContent>
        </DropdownMenu>
      </span>
    );
  } else {
    download = (
      <TableAction icon="download" label={downloadLabel} href={url()} download />
    );
  }

  const renameButton = <TableAction icon="edit" label={t("browse.rename", { name: item.name })} onClick={() => onRename(item)} />;
  const deleteButton = <TableAction icon="delete" label={t("browse.delete", { name: item.name })} />;
  return (
    <span className="inline-flex items-center gap-0.5">
      {download}
      {reasonText ? <DisabledReason reason={reasonText}>{renameButton}</DisabledReason> : renameButton}
      {reasonText
        ? <DisabledReason reason={reasonText}>{deleteButton}</DisabledReason>
        : (
          <ConfirmPopover
            destructive
            title={<span className="[overflow-wrap:anywhere]">{t("browse.deleteConfirm", { name: item.name })}</span>}
            confirmText={t("browse.deleteOk")}
            cancelText={t("browse.cancel")}
            onConfirm={() => onDelete(item)}
            trigger={deleteButton}
          >
            <div className="text-label text-fg-muted [overflow-wrap:anywhere]">{t("browse.deleteDescription")}</div>
          </ConfirmPopover>
        )}
    </span>
  );
}
