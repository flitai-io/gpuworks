import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import type { AppInstance } from "../../appsApi";
import { appInstancePath } from "./appEntry";
import type { useInstanceActions } from "./useInstanceActions";

interface Item {
  key: string;
  label: string;
  danger?: boolean;
  onSelect: () => void;
}

/**
 * The ⋮ menu of an instance: its details, then what the server lets the
 * administrator do now (open, run tasks, start, stop, restart), with delete
 * last under a rule. Stopping, restarting and deleting ask first, in the
 * confirmation the actions open, since a menu closes when an item is chosen.
 */
export default function AppInstanceMenu({ instance, actions, onDetails }: {
  instance: AppInstance;
  actions: ReturnType<typeof useInstanceActions>;
  /** Opens the quick-look drawer. */
  onDetails: (instance: AppInstance) => void;
}) {
  const { t } = useTranslation("apps");
  const navigate = useNavigate();
  const can = (action: string) => instance.actions.includes(action);
  const plain: Item[] = [{ key: "details", label: t("myApps.details"), onSelect: () => onDetails(instance) }];
  if (can("open")) plain.push({ key: "open", label: t("actions.open"), onSelect: () => navigate(appInstancePath(instance.id)) });
  if (can("run_jobs")) plain.push({ key: "jobs", label: t("myApps.runTasks"), onSelect: () => navigate(`${appInstancePath(instance.id)}?tab=jobs`) });
  if (can("start")) plain.push({ key: "start", label: t("actions.start"), onSelect: () => actions.start(instance) });
  if (can("stop")) plain.push({ key: "stop", label: t("actions.stop"), onSelect: () => actions.stop(instance) });
  if (can("restart")) plain.push({ key: "restart", label: t("actions.restart"), onSelect: () => actions.restart(instance) });
  const danger: Item[] = can("delete") ? [{ key: "delete", label: t("actions.delete"), danger: true, onSelect: () => actions.remove(instance) }] : [];
  const item = (entry: Item, index: number) => (
    <MenuItem key={entry.key} index={index} label={entry.label} onSelect={entry.onSelect}
      className={entry.danger ? "text-fg-danger [&_*]:text-fg-danger" : undefined} />
  );
  const busy = actions.busy?.id === instance.id;
  return (
    <DropdownMenu>
      <DropdownTrigger render={<Button variant="ghost" size="sm" iconOnly loading={busy} aria-label={t("myApps.menu", { name: instance.name })}><ConsoleIcon.more size={16} /></Button>} />
      <DropdownContent align="end">
        {plain.map(item)}
        {danger.length > 0 && <DropdownSeparator />}
        {danger.map((entry, index) => item(entry, plain.length + index))}
      </DropdownContent>
    </DropdownMenu>
  );
}
