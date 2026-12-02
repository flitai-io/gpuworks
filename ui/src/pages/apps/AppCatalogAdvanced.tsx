import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

/**
 * The fold at the bottom of an app or instance drawer for what only someone
 * debugging reads (generation, ports, the app file). Closed until opened.
 */
export default function AppAdvanced({ children }: { children: ReactNode }) {
  const { t } = useTranslation("apps");
  return (
    <details className="group rounded-xl border border-border-subtle">
      <summary className="cursor-pointer select-none px-3 py-2 font-semibold text-fg-default marker:text-fg-subtle">{t("catalog.advanced")}</summary>
      <div className="flex flex-col gap-3 px-3 pb-3 pt-1">{children}</div>
    </details>
  );
}
