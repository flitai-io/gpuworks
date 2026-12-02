import { useTranslation } from "react-i18next";

/**
 * A read-only view of an app file with its line numbers, so a problem's
 * "line 12" can be found. The numbers are not part of the text: selecting
 * and copying takes the file.
 */
export default function AppCatalogSource({ text }: { text: string }) {
  const { t } = useTranslation("apps");
  const lines = text.replace(/\n$/, "").split("\n");
  return (
    <div role="region" aria-label={t("catalog.file")} tabIndex={0} className="flex max-h-96 overflow-auto rounded-lg border border-border-subtle bg-surface-base font-mono text-label">
      <div aria-hidden="true" className="select-none border-r border-border-subtle px-2 py-2 text-right text-fg-subtle">
        {lines.map((_, index) => <div key={index}>{index + 1}</div>)}
      </div>
      <pre className="m-0 min-w-0 flex-1 px-3 py-2"><code>{text}</code></pre>
    </div>
  );
}
