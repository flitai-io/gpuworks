import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import type { AppDataDir, AppInstanceDetail } from "../../appsApi";
import { storageDetailPath } from "../storage/storageLinks";
import { appText } from "./appDisplay";

/** The data directories with a purpose first, each group in the server's order (parents first). */
export function orderDataDirs(dirs: AppDataDir[], language: string): AppDataDir[] {
  const labelled = dirs.filter((dir) => appText(language, dir.label).trim() !== "");
  return [...labelled, ...dirs.filter((dir) => appText(language, dir.label).trim() === "")];
}

/**
 * AppDataDirs lists where each container directory of the instance lives on
 * its storage, what it is for when the app says, and a link to the storage's
 * Browse tab.
 */
export default function AppDataDirs({ instance }: { instance: AppInstanceDetail }) {
  const { t, i18n } = useTranslation("apps");
  const dirs = orderDataDirs(instance.data_dirs ?? [], i18n.language);
  if (dirs.length === 0) return <p className="text-fg-muted">{t("details.noDataDirs")}</p>;
  const storage = instance.storage_name || `#${instance.storage_id}`;
  return (
    <ul aria-label={t("details.dataDirs")} className="flex flex-col gap-3">
      {dirs.map((dir) => {
        const label = appText(i18n.language, dir.label);
        return (
          <li key={`${dir.mount}|${dir.path}`} aria-label={label || dir.mount} className="flex min-w-0 flex-col gap-0.5">
            {label && <span className="font-medium">{label}</span>}
            <span className="flex flex-wrap items-center gap-2">
              <code>{dir.mount}</code>
              {dir.read_only && <Badge status="neutral">{t("details.readOnly")}</Badge>}
            </span>
            <span className="flex flex-wrap items-baseline gap-2 text-fg-muted">
              <span className="break-all">{t("details.dataDirWhere", { storage, path: dir.path })}</span>
              {instance.storage_id > 0 && <Button asChild variant="link" size="sm" className="p-0"><Link to={storageDetailPath(instance.storage_id, "browse")}>{t("details.browse")}</Link></Button>}
            </span>
          </li>
        );
      })}
    </ul>
  );
}
