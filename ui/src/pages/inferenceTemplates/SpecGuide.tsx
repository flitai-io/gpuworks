import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { InferenceSpec } from "../../api";

export default function SpecGuide({ spec, text, children }: {
  spec?: InferenceSpec;
  text: string;
  children: (content: string) => ReactNode;
}) {
  const { t, i18n } = useTranslation("inferenceTemplates");
  const [open, setOpen] = useState(false);
  const guide = spec?.guide;
  if (!guide) {
    return <div className="grid min-w-0 gap-3">
      <p className="text-body text-fg-muted">{t("detail.sharedGuide")}</p>
      {children(text)}
    </div>;
  }
  const selected = (i18n.language.startsWith("zh") ? guide.zh_cn : guide.en) || guide.en || guide.zh_cn;
  return <div className="grid min-w-0 gap-3">
    {selected ? children(selected) : <p>{t("detail.noPlanGuide")}</p>}
    <details className="min-w-0" onToggle={event => setOpen(event.currentTarget.open)}>
      <summary className="cursor-pointer text-body text-fg-brand">{t("detail.allPlansGuide")}</summary>
      {open && children(text)}
    </details>
  </div>;
}
