import { useTranslation } from "react-i18next";
import type { DetectedTemplateChip } from "../../api";
import VendorLogo from "../../components/VendorLogo";
import { Button } from "../../components/ui/button";
import { FilterChips } from "../../ui-kit/FilterChips";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { chipDisplayLabel, chipKey } from "../inferenceTemplateFlat";
import { useVendorDictionary } from "../../hooks/useVendorDictionary";
import { compareVendors } from "../../vendors";
import { vendorName } from "../../vendorName";
import { filterLabel } from "./TemplateFilterPanel";

export function TemplateHardwareFilters({ chips, detectedKeys, value, vendorCounts, selectedVendors = [], onChange, onChoose }: {
  chips: DetectedTemplateChip[]; detectedKeys: Set<string>; value: string[];
  vendorCounts?: ReadonlyMap<string, number>; selectedVendors?: string[];
  onChange: (value: string[], vendors: string[]) => void;
  onChoose?: () => void;
}) {
  const { t } = useTranslation("inferenceTemplates");
  useVendorDictionary();
  const vendors = [...new Set(chips.map(chip => chip.vendor))].sort(compareVendors);
  const brands = [...(vendorCounts ?? [])].filter(([, count]) => count > 0).sort(([a], [b]) => compareVendors(a, b));
  const all = !value.length && !selectedVendors.length;
  return <section className="template-hardware-filters template-filter-row">
    <span className="template-filter-label">{t("chips.mine")}</span>
    <div className="template-hardware-groups">
      {(!!chips.length || !!brands.length || !all) && <Button variant="tertiary" size="sm" active={all} aria-pressed={all}
        className={all ? "text-fg-brand" : undefined} onClick={() => onChange([], [])}>{t("filters.all")}</Button>}
      {!!brands.length && <FilterChips multiple className="template-hardware-brands" label={t("chips.vendorLabel")} value={selectedVendors}
        onChange={keys => onChange(value, keys.filter(key => vendorCounts?.get(key)))}
        items={brands.map(([vendor, count]) => ({ value: vendor, count, label: filterLabel("vendor", vendor, vendorName(vendor, t)) }))} />}
      {vendors.map(vendor => <FilterChips key={vendor} multiple className="template-hardware-group"
        label={vendorName(vendor, t)} value={value} onChange={keys => onChange(keys, selectedVendors)}
        items={chips.filter(chip => chip.vendor === vendor).map((chip, index) => ({
          value: chipKey(chip),
          label: <span className="inline-flex min-w-0 items-center">
            {index === 0 && <span aria-hidden className="mr-1 inline-flex"><VendorLogo vendor={vendor} size={16} /></span>}
            <i aria-hidden className={`template-chip-dot shrink-0${detectedKeys.has(chipKey(chip)) ? "" : " is-hypothetical"}`} />
            <span className="truncate" title={chipDisplayLabel(chip)}>{chipDisplayLabel(chip)}</span>
          </span>,
        }))} />)}
      <Button variant="ghost" className="text-fg-brand" size="sm" leadingIcon={ConsoleIcon.add} disabled={!onChoose} onClick={onChoose}>
        {t(chips.length ? "chips.addWatch" : "chips.choose")}
      </Button>
    </div>
  </section>;
}
