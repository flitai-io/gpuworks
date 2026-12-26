import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { fromMarkdown } from "mdast-util-from-markdown";
import type { InferenceSpec, InferenceTemplate } from "../../api";
import { specDisplayName } from "../inferenceTemplateFlat";

function selectedSections(text: string, spec: InferenceSpec, specs: InferenceSpec[]) {
  if (specs.filter(item => item.name === spec.name).length !== 1) return "";
  const names = new Set(specs.map(item => item.name));
  const sections: string[] = [];
  let start: number | undefined;
  let depth = 0;
  for (const node of fromMarkdown(text).children) {
    if (node.type !== "heading" || !node.position) continue;
    const ids = node.children.flatMap(child => child.type === "inlineCode" && names.has(child.value) ? [child.value] : []);
    if (start !== undefined && (node.depth <= depth || ids.length)) {
      sections.push(text.slice(start, node.position.start.offset).trim());
      start = undefined;
    }
    if (ids.length === 1 && ids[0] === spec.name) {
      start = node.position.start.offset;
      depth = node.depth;
    }
  }
  if (start !== undefined) sections.push(text.slice(start).trim());
  return sections.join("\n\n");
}

export default function SpecGuide({ model, spec, text, children }: {
  model: InferenceTemplate;
  spec?: InferenceSpec;
  text: string;
  children: (content: string) => ReactNode;
}) {
  const { t, i18n } = useTranslation("inferenceTemplates");
  const [open, setOpen] = useState(false);
  const scoped = useMemo(() => spec && model.specs.length > 1 ? selectedSections(text, spec, model.specs) : null, [model.specs, spec, text]);
  if (!spec || scoped === null) return children(text);
  return <div className="grid min-w-0 gap-3">
    <h2 className="text-heading font-semibold">{specDisplayName(spec, i18n.language)}</h2>
    {scoped ? children(scoped) : <p>{t("detail.noPlanGuide")}</p>}
    <details className="min-w-0" onToggle={event => setOpen(event.currentTarget.open)}>
      <summary className="cursor-pointer text-body text-fg-brand">{t("detail.allPlansGuide")}</summary>
      {open && children(text)}
    </details>
  </div>;
}
