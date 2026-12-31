import { useTranslation } from "react-i18next";
import type { ComputeContainer } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import type { ContainerActions } from "./useContainerActions";

/** The buttons the server lists for this container. */
export default function DrawerActions({ container, actions, onStartWith, onKeep, onSave, onMove, onDeleted }: {
  container: ComputeContainer;
  actions: ContainerActions;
  /** This and onMove are undefined until it is known what the site offers; a privileged container always starts with its whole node. */
  onStartWith?: () => void;
  onKeep: () => void;
  onSave: () => void;
  onMove?: () => void;
  onDeleted: () => void;
}) {
  const { t } = useTranslation("computeContainers");
  const can = (action: ComputeContainer["actions"][number]) => container.actions.includes(action);
  const busy = actions.pending === container.id;
  const stopLabel = t(container.state === "waiting" ? "action.leaveQueue" : "action.stop");
  return (
    <div className="flex flex-wrap gap-2">
      {can("start") && <Button variant="primary" leadingIcon={ConsoleIcon.start} loading={busy} onClick={() => void actions.start(container)}>{t("action.start")}</Button>}
      {can("start") && onStartWith && <Button variant="secondary" disabled={busy} onClick={onStartWith}>{t("action.startWith")}</Button>}
      {can("stop") && (
        <ConfirmPopover title={t("stop.title", { name: container.name })} onConfirm={() => actions.stop(container.id)} trigger={<Button variant="secondary" leadingIcon={container.state === "waiting" ? ConsoleIcon.cancel : ConsoleIcon.stop} disabled={busy}>{stopLabel}</Button>}>
          <p>{t("stop.body")}</p>
        </ConfirmPopover>
      )}
      {can("restart") && (
        <ConfirmPopover title={t("restart.title", { name: container.name })} onConfirm={() => actions.restart(container.id)} trigger={<Button variant="secondary" leadingIcon={ConsoleIcon.refresh} disabled={busy}>{t("action.restart")}</Button>}>
          <p>{t("restart.body")}</p>
        </ConfirmPopover>
      )}
      {can("keep") && <Button variant="secondary" disabled={busy} onClick={onKeep}>{t("action.keep")}</Button>}
      {can("save_image") && <Button variant="secondary" disabled={busy} onClick={onSave}>{t("action.saveImage")}</Button>}
      {can("move") && onMove && <Button variant="secondary" disabled={busy} onClick={onMove}>{t("action.move")}</Button>}
      {can("delete") && (
        <ConfirmPopover destructive title={t("delete.title", { name: container.name })} confirmText={t("action.delete")}
          onConfirm={async () => { if (await actions.remove(container.id)) onDeleted(); }}
          trigger={<Button variant="destructive" leadingIcon={ConsoleIcon.delete} disabled={busy}>{t("action.delete")}</Button>}>
          <p>{t("delete.body")}</p>
        </ConfirmPopover>
      )}
    </div>
  );
}
