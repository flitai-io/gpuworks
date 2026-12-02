import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { Tooltip } from "../../components/ui/tooltip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { confirm, message } from "../../ui-kit/feedback";
import { taskRequest, taskRetryPath, tasksApi, type Task, type TaskAction } from "../../tasksApi";

/**
 * The actions a task offers, as the server lists them (`actions`), in the
 * order of the menu: open, retry, then the ones that stop or remove it. An
 * action whose kind has no route here is left out; whether it is allowed is
 * never decided on this side.
 */
export function offeredActions(task: Pick<Task, "actions" | "kind" | "id" | "node_uuid" | "parent">): TaskAction[] {
  return (["open", "retry", "cancel", "delete"] as const).filter((action) => {
    if (!task.actions.includes(action)) return false;
    if (action === "retry") return taskRetryPath(task) != null;
    if (action === "cancel" || action === "delete") return taskRequest(action, task) != null;
    return true;
  });
}

/** TaskRowMenu is the ⋮ menu of a task row. Cancel and delete ask first, and the list reads again when they are done. */
export default function TaskRowMenu({ task, onChanged }: { task: Task; onChanged: () => void }) {
  const { t } = useTranslation("tasks");
  const navigate = useNavigate();
  const actions = offeredActions(task);
  if (actions.length === 0) return null;

  const ask = (action: "cancel" | "delete") => {
    const request = taskRequest(action, task);
    if (!request) return;
    confirm({
      title: t(`confirm.${action}.title`),
      content: <p>{t(`confirm.${action}.body`, { title: task.title })}</p>,
      okText: t(`confirm.${action}.ok`),
      cancelText: action === "cancel" ? t("confirm.cancel.keep") : undefined,
      okButtonProps: { danger: true },
      onOk: async () => {
        await tasksApi.send(request);
        message.success(t(`confirm.${action}.done`, { title: task.title }));
        onChanged();
      },
    });
  };
  const run = (action: TaskAction) => {
    if (action === "open") navigate(task.link);
    else if (action === "retry") { const path = taskRetryPath(task); if (path) navigate(path); }
    else ask(action);
  };
  const plain = actions.filter((action) => action !== "cancel" && action !== "delete");
  const danger = actions.filter((action) => action === "cancel" || action === "delete");
  const icon = { open: ConsoleIcon.external, retry: ConsoleIcon.refresh, cancel: ConsoleIcon.block, delete: ConsoleIcon.delete } as const;
  const item = (action: TaskAction, index: number) => (
    <MenuItem key={action} index={index} icon={icon[action]} label={t(`action.${action}`)}
      className={action === "cancel" || action === "delete" ? "text-fg-danger [&_*]:text-fg-danger" : undefined} onSelect={() => run(action)} />
  );
  const label = t("action.menu", { title: task.title });
  return (
    <DropdownMenu>
      <Tooltip content={t("action.more")}>
        <span className="inline-flex">
          <DropdownTrigger render={<Button variant="ghost" size="sm" iconOnly aria-label={label}><ConsoleIcon.more size={16} /></Button>} />
        </span>
      </Tooltip>
      <DropdownContent align="end">
        {plain.map((action, index) => item(action, index))}
        {plain.length > 0 && danger.length > 0 && <DropdownSeparator />}
        {danger.map((action, index) => item(action, plain.length + index))}
      </DropdownContent>
    </DropdownMenu>
  );
}
