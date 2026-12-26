import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Combobox, ComboboxContent, ComboboxEmpty, ComboboxGroup, ComboboxInput, ComboboxItem, ComboboxLabel, ComboboxList,
} from "../../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "../../ui-kit/comboboxKeys";
import { Spinner } from "../../ui-kit/Spinner";

export type MetricGroup = { label: string; metrics: { name: string; description?: string }[] };

/**
 * MetricPicker chooses one metric from the catalog, grouped by what measures
 * it and searched by name. There is always a metric chosen: emptying the
 * field only searches afresh, and leaving it puts the chosen name back.
 */
export default function MetricPicker({ value, onChange, groups, loading, label }: {
  value: string; onChange: (metric: string) => void; groups: MetricGroup[]; loading: boolean; label: string;
}) {
  const { t } = useTranslation("common");
  // What is typed; null while the field shows the chosen metric.
  const [search, setSearch] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const shown = useMemo(() => {
    const query = (search ?? "").trim().toLowerCase();
    return groups
      .map((group) => ({ ...group, metrics: group.metrics.filter((metric) => metric.name.toLowerCase().includes(query)) }))
      .filter((group) => group.metrics.length > 0);
  }, [groups, search]);
  return (
    <Combobox<string>
      autoHighlight={search !== null}
      items={shown.flatMap((group) => group.metrics.map((metric) => metric.name))}
      filter={null}
      value={value}
      onValueChange={(next) => { if (next) onChange(next); }}
      inputValue={search ?? value}
      onInputValueChange={(text, details) => { if (details.reason === "input-change") setSearch(text); }}
      open={open}
      onOpenChange={(next) => { setOpen(next); if (!next) setSearch(null); }}
    >
      <ComboboxInput aria-label={label} className="w-70 max-w-full" triggerAriaLabel={t("picker.open")}
        onKeyDown={event => { keepChoiceOnEscape(event); selectOnTab(event, loading); }} onBlur={() => { if (!open) setSearch(null); }} onClick={(event) => { if (search === null) event.currentTarget.select(); }}
        onFocus={(event) => event.currentTarget.select()} />
      <ComboboxContent>
        <ComboboxEmpty>{loading ? <Spinner label={t("picker.loading")} /> : t("dataTable.empty")}</ComboboxEmpty>
        <ComboboxList>
          {shown.map((group) => (
            <ComboboxGroup key={group.label}>
              <ComboboxLabel>{group.label}</ComboboxLabel>
              {group.metrics.map((metric) => <ComboboxItem key={metric.name} value={metric.name} title={metric.description}>{metric.name}</ComboboxItem>)}
            </ComboboxGroup>
          ))}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  );
}
