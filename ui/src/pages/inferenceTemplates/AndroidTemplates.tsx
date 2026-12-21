import { useTranslation } from "react-i18next";
import type { AndroidTemplate } from "../../api";

export function AndroidTemplates({ items, expanded }: { items: AndroidTemplate[]; expanded: boolean }) {
  const { t } = useTranslation("inferenceTemplates");
  if (!items.length) return null;
  return <details className="rounded-lg border p-4" open={expanded}>
    <summary className="cursor-pointer font-medium">{t("android.title", { count: items.length })}</summary>
    <p className="my-3 text-sm text-fg-muted">{t("android.help")}</p>
    <div className="grid gap-3 md:grid-cols-2">
      {items.map((item) => <article key={item.id} className="min-w-0 rounded-lg border p-3">
        <strong>{item.name}</strong>
        <div className="my-1 text-sm text-fg-muted">{item.engine} · {item.arch_id} · {item.start ? t("android.local") : t("android.reference")}</div>
        <a className="break-all text-sm underline" target="_blank" rel="noreferrer" href={`https://www.modelscope.cn/models/${item.repo}`}>{item.repo}</a>
        <code className="block break-all text-xs">{item.model_file}</code>
        {item.start && <code className="mt-2 block break-all text-xs">python3 phone.py SERIAL {item.start}</code>}
      </article>)}
    </div>
  </details>;
}
