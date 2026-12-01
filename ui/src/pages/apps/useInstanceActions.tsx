import { useState } from "react";
import { useTranslation } from "react-i18next";
import { confirm, message } from "../../ui-kit/feedback";
import { appsApi, type AppInstance } from "../../appsApi";
import { appErrorText } from "./appDisplay";

export type InstanceAction = "start" | "stop" | "restart" | "delete";

/**
 * useInstanceActions runs an instance's lifecycle actions. Stopping,
 * restarting and deleting interrupt what the app is doing, so they ask
 * first; a refusal is the server's error in the reader's language, shown in
 * the confirmation (which stays open) or as a toast for start. busy names
 * the instance and action in flight.
 */
export function useInstanceActions(onChanged: (action: InstanceAction, instance: AppInstance) => void) {
  const { t } = useTranslation("apps");
  const [busy, setBusy] = useState<{ id: string; action: InstanceAction }>();

  const run = async (action: InstanceAction, instance: AppInstance) => {
    setBusy({ id: instance.id, action });
    try {
      const call = { start: appsApi.start, stop: appsApi.stop, restart: appsApi.restart, delete: appsApi.deleteInstance }[action];
      await call(instance.id);
      message.success(t(`done.${action}`, { name: instance.name }));
      onChanged(action, instance);
    } catch (error) {
      // The confirmation shows the error and stays open; start has none.
      throw new Error(appErrorText(t, error));
    } finally {
      setBusy(undefined);
    }
  };

  const ask = (action: Exclude<InstanceAction, "start">, instance: AppInstance) => {
    confirm({
      title: t(`confirm.${action}Title`, { name: instance.name }),
      content: <p>{t(`confirm.${action}Content`)}</p>,
      okText: t(`actions.${action}`),
      okButtonProps: action === "delete" ? { danger: true } : undefined,
      onOk: () => run(action, instance),
    });
  };

  return {
    busy,
    start: (instance: AppInstance) => { run("start", instance).catch((error: Error) => message.error(error.message)); },
    stop: (instance: AppInstance) => ask("stop", instance),
    restart: (instance: AppInstance) => ask("restart", instance),
    remove: (instance: AppInstance) => ask("delete", instance),
  };
}
