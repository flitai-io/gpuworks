import { TableAction, TableMenuItem } from "@/components/resourceTable/TableAction";
import { useTranslation } from "react-i18next";
import { useOptionalAssistant } from "../../assistant/AssistantContext";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../../components/ui/dropdown";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import type { ModelCore } from "../../api";
import { IconAction } from "./IconAction";
import { FolderAddIcon } from "./icons";

/** A model row's actions in the list view; the rarer ones and the deletion are in the menu. */
export default function ModelRowActions({ model, canDistribute, canDelete, canAsk, onDownload, onCopy, onRegisterPath, onDelete }: {
  model: ModelCore;
  canDistribute: boolean;
  canDelete: boolean;
  canAsk: boolean;
  onDownload: () => unknown;
  onCopy: () => unknown;
  onRegisterPath: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation("models");
  const { t: ai } = useTranslation("ai");
  const assistant = useOptionalAssistant();
  const local = model.source === "local";
  const ask = () => assistant?.start("model.fit", { kind: "model", id: model.id, label: model.name || model.source_id });
  const fit = ai("task.model.fit.action");
  const showFitInMenu = !local && canAsk && canDistribute;
  const register = t("action.registerExistingPath");
  const remove = t("action.deleteModel");
  return <span className="model-row-actions inline-flex items-center gap-0.5">
    {canDistribute && !local && <IconAction label={t("action.downloadToNode")} tip={t("action.downloadFromSource")} icon={ConsoleIcon.download} onAction={onDownload} />}
    {canDistribute && <IconAction label={t("action.copyTo")} icon={ConsoleIcon.copy} onAction={onCopy} />}
    {canAsk && !showFitInMenu && <TableAction icon="assistant" label={fit} onClick={ask} />}
    {local && !canAsk ? <>
      {canDistribute && <TableAction icon={FolderAddIcon} label={register} onClick={onRegisterPath} />}
      {canDelete && <TableAction icon="delete" label={remove} onClick={onDelete} />}
    </> : (canDistribute || canDelete) && <DropdownMenu>
      <DropdownTrigger render={<TableAction icon="more" label={t("action.more")} />} />
      <DropdownContent align="end">
        {showFitInMenu && <TableMenuItem index={0} icon={ConsoleIcon.assistant} label={fit} onSelect={ask} />}
        {canDistribute && <TableMenuItem index={showFitInMenu ? 1 : 0} icon={FolderAddIcon} label={register} onSelect={onRegisterPath} />}
        {canDistribute && canDelete && <DropdownSeparator />}
        {canDelete && <TableMenuItem index={Number(showFitInMenu) + Number(canDistribute)} icon={ConsoleIcon.delete} label={remove} danger onSelect={onDelete} />}
      </DropdownContent>
    </DropdownMenu>}
  </span>;
}
