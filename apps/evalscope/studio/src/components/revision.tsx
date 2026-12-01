import { App } from "antd";
import { useTranslation } from "react-i18next";
import { StudioApiError } from "../api/client";
import { errorText } from "./ErrorAlert";

/**
 * Save helper for revisioned library objects (api.md §0.1): on 409
 * `studio.revision_conflict` asks whether to load the latest version or
 * overwrite (= resubmit with the current revision from `params.current`).
 */
export function useSaveWithConflict() {
  const { modal, message } = App.useApp();
  const { t } = useTranslation();
  return async function save<T, C extends { revision: number }>(
    attempt: (revision: number | undefined) => Promise<T>,
    revision: number | undefined,
    handlers: { onReload: (current: C) => void; onSaved?: (v: T) => void },
  ): Promise<T | null> {
    try {
      const v = await attempt(revision);
      handlers.onSaved?.(v);
      message.success(t("common:save.saved"));
      return v;
    } catch (e) {
      if (e instanceof StudioApiError && e.code === "studio.revision_conflict") {
        const current = e.params.current as C | undefined;
        return await new Promise<T | null>((resolve) => {
          modal.confirm({
            title: t("common:save.conflictTitle"),
            content: t("common:save.conflictBody"),
            okText: t("common:save.overwrite"),
            cancelText: t("common:save.loadLatest"),
            okButtonProps: { danger: true },
            onOk: async () => {
              try {
                const v = await attempt(current?.revision);
                handlers.onSaved?.(v);
                message.success(t("common:save.saved"));
                resolve(v);
              } catch (e2) {
                message.error(errorText(e2));
                resolve(null);
              }
            },
            onCancel: () => {
              if (current) handlers.onReload(current);
              resolve(null);
            },
          });
        });
      }
      throw e;
    }
  };
}
