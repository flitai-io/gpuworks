import { useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { Button } from "../../components/ui/button";
import VendorLogo from "../../components/VendorLogo";
import { engineDisplayName, engineLogo } from "../../engineLabels";
import { templateModelTypeLabelKey, templateModelTypes, type TemplateModelType } from "../../modelInference";
import { FilterChips } from "../../ui-kit/FilterChips";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { modelOrganizationName } from "../inferenceTemplatePresentation";
import { OrganizationAvatar } from "./TemplateName";

export function readFilter(params: URLSearchParams, name: string) {
  const values = params.getAll(name).map(value => value.trim()).filter(Boolean);
  return [...new Set(name === "provider" || name === "gpu_vendor" ? values.map(value => value.toLowerCase()) : values)];
}

export function readOperations(params: URLSearchParams) {
  return readFilter(params, "operation").filter((key): key is TemplateModelType => templateModelTypes.includes(key as TemplateModelType));
}

type Selection<T extends string = string> = { value: T[]; onChange: (keys: T[]) => void };
type ProviderSelection = Selection & { counts: Map<string, number> };

const initialProviders = 10;
const initialTypes = 6;

type MarkField = "provider" | "vendor" | "engine" | "source";

function filterMark(field: MarkField, value: string) {
  if (field === "provider") return <OrganizationAvatar modelID={value + "/"} size={16} />;
  if (field === "vendor") return <VendorLogo vendor={value} size={14} />;
  if (field === "engine") {
    const logo = engineLogo(value);
    return logo ? <img src={logo} alt="" width={16} height={16} className="size-4 object-contain" /> : <ConsoleIcon.terminal size={16} />;
  }
  if (field === "source") {
    if (value === "official") return <ConsoleIcon.platforms size={16} />;
    if (value === "community") return <ConsoleIcon.tenants size={16} />;
    if (value === "imported") return <ConsoleIcon.download size={16} />;
    if (value === "user") return <ConsoleIcon.account size={16} />;
    return <ConsoleIcon.inferenceTemplates size={16} />;
  }
}

export function filterLabel(field: MarkField, value: string, name: string) {
  return <span className="inline-flex min-w-0 items-center gap-1 align-middle">
    <span aria-hidden className="inline-flex shrink-0">{filterMark(field, value)}</span>
    <span className="truncate">{name}</span>
  </span>;
}

function ProviderFilters({ counts, value, onChange }: ProviderSelection) {
  const { t } = useTranslation("inferenceTemplates");
  const [expanded, setExpanded] = useState(false);
  const items = [...counts].filter(([, count]) => count > 0).map(([key, count]) => ({
    value: key, count, name: modelOrganizationName(key, t),
  })).sort((a, b) => b.count - a.count || a.name.localeCompare(b.name));
  const primary = items.filter((item, index) => index < initialProviders || value.includes(item.value));
  const more = items.length - primary.length;
  return <div className="template-filter-row">
    <span className="template-filter-label">{t("filters.modelProvider")}</span>
    {!items.length ? <span className="py-1 text-body text-fg-muted">{t("filters.noProviders")}</span> :
      <FilterChips multiple className="min-w-0" label={t("filters.modelProvider")} allLabel={t("filters.all")}
        value={value} onChange={keys => onChange(keys.filter(key => (counts.get(key) ?? 0) > 0))}
        items={(expanded ? items : primary).map(({ value, name, count }) => ({
          value, count, label: filterLabel("provider", value, name),
        }))}>
        {more > 0 && <Button size="sm" variant="ghost" className="text-fg-brand" aria-expanded={expanded}
          onClick={() => setExpanded(current => !current)}>
          {expanded ? t("filters.lessProviders") : t("filters.moreProviders", { count: more })}
        </Button>}
      </FilterChips>}
  </div>;
}

type FilterSectionProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  summary: string[];
  collapsedBadges?: ReactNode;
  onClear: () => void;
  children: ReactNode;
};

export function TemplateFilterSection({ open, onOpenChange, summary, collapsedBadges, onClear, children }: FilterSectionProps) {
  const { t } = useTranslation("inferenceTemplates");
  return <Accordion className="template-filter-panel" value={open ? "filters" : ""} onValueChange={(value: string) => onOpenChange(value === "filters")}>
    <AccordionItem value="filters" className="[&>div.pointer-events-none]:hidden">
      <div className="template-filter-heading">
        <div className="min-w-0 w-full">
          <AccordionTrigger className="px-3 py-2 [&>span]:min-w-0 [&>span:first-child]:grid-cols-1 [&>span:first-child]:pr-24">
            <span className="template-filter-summary flex min-w-0 items-center gap-3">
              <span className="shrink-0">{t("filters.title")}</span>
              {collapsedBadges ? (
                !open && summary.length > 0 && <span className="template-filter-badges flex min-w-0 flex-wrap items-center gap-1.5">{collapsedBadges}</span>
              ) : (
                <span className="truncate text-label font-normal text-fg-muted" title={summary.join(" · ")}>{summary.join(" · ")}</span>
              )}
            </span>
          </AccordionTrigger>
        </div>
        <Button className="template-filter-clear z-action disabled:pointer-events-auto" variant="ghost" size="sm" disabled={!summary.length}
          onClick={onClear}>{t("filters.clear")}</Button>
      </div>
      <AccordionContent className="relative bg-surface-floating">{children}</AccordionContent>
    </AccordionItem>
  </Accordion>;
}

export function TemplateFilterPanel({ providers, operations, engines, children, ...section }: FilterSectionProps & {
  providers?: ProviderSelection;
  operations: Selection<TemplateModelType> & { counts: ReadonlyMap<string, number> };
  engines: Selection & { options: string[] };
}) {
  const { t } = useTranslation("inferenceTemplates");
  const names = providers?.value.map(key => modelOrganizationName(key, t)) ?? [];
  const [showTypes, setShowTypes] = useState(false);
  const types = templateModelTypes.filter(type => (operations.counts.get(type) ?? 0) > 0);
  const primary = types.filter((type, index) => index < initialTypes || operations.value.includes(type));
  const moreTypes = types.length - primary.length;
  const selected = [...names, ...section.summary, ...operations.value.map(type => t(templateModelTypeLabelKey[type])),
    ...engines.value.map(value => engineDisplayName(value))].filter(Boolean);
  return <TemplateFilterSection {...section} summary={selected}>
    {providers && <ProviderFilters {...providers} />}
    {children}
    <div className="template-filter-row">
      <span className="template-filter-label">{t("filters.modelType")}</span>
      <FilterChips<TemplateModelType> multiple label={t("filters.operationAria")} allLabel={t("filters.all")}
        value={operations.value} onChange={keys => operations.onChange(keys.filter(key => types.includes(key)))}
        items={(showTypes ? types : primary).map(value => ({ value, label: t(templateModelTypeLabelKey[value]), count: operations.counts.get(value) }))}>
        {!types.length && <Button variant="tertiary" size="sm" disabled>{t(templateModelTypeLabelKey["openai.chat"])}</Button>}
        {moreTypes > 0 && <Button size="sm" variant="ghost" className="text-fg-brand" aria-expanded={showTypes}
          onClick={() => setShowTypes(show => !show)}>
          {showTypes ? t("filters.lessTypes") : t("filters.moreTypes", { count: moreTypes })}
        </Button>}
      </FilterChips>
    </div>
    <div className="template-filter-row">
      <span className="template-filter-label">{t("columns.engine")}</span>
      <FilterChips multiple label={t("columns.engine")} allLabel={t("filters.all")} value={engines.value} onChange={engines.onChange}
        items={engines.options.map(value => ({ value, label: filterLabel("engine", value, engineDisplayName(value)) }))} />
    </div>
  </TemplateFilterSection>;
}
