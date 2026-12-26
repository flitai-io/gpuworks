import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Tooltip } from "../../components/ui/tooltip";
import type { Storage } from "../../storageTypes";
import { storageTypeLabel } from "../../storageDisplay";

/** Marks of a storage: default, and read-only when it is disabled. `withType` adds its type first. */
export default function StorageTags({ storage, withType = false }: { storage: Storage; withType?: boolean }) {
  const { t } = useTranslation("storage");
  return (
    <>
      {withType && <Badge size="sm" color="blue">{storageTypeLabel(t, storage.type)}</Badge>}
      {storage.is_default && <Badge size="sm" color="amber">{t("tag.default")}</Badge>}
      {!storage.enabled && <Tooltip content={t("tag.readOnlyHelp")}><Badge size="sm" status="warning" tabIndex={0}>{t("tag.readOnly")}</Badge></Tooltip>}
    </>
  );
}
