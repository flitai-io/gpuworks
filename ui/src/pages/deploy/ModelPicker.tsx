import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Combobox, ComboboxInput, ComboboxContent, ComboboxEmpty, ComboboxList, ComboboxItem } from "../../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "../../ui-kit/comboboxKeys";
import { useDisabled } from "../../ui-kit/DisabledScope";
import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { api, usePolling, type ModelCore } from "../../api";
import { ModelSourceTag } from "../ModelsPageParts";
import ModelRegistrationDetails from "./ModelRegistrationDetails";

/** How many models one search offers; typing narrows the list on the server. */
export const MODEL_PICKER_PAGE_SIZE = 50;

const modelLabel = (model: ModelCore): ReactNode => (
  <span className="inline-flex items-center flex-wrap gap-[6px]">
    <span>{model.name || model.source_id}</span>
    <ModelSourceTag source={model.source} />
    <ModelRegistrationDetails model={model} />
  </span>
);

/**
 * ModelPicker selects the model to deploy by searching the registered models
 * on the server (GET /models with page parameters) instead of listing them
 * all. The chosen model keeps its name when a search leaves it out: the page
 * reads it by id and passes it in as `selected`.
 *
 * It works as a form control (value/onChange).
 */
export default function ModelPicker({
  value,
  onChange,
  selected,
  id,
  ariaLabel,
  disabled: ownDisabled,
  ...aria
}: {
  value?: number;
  onChange?: (value: number | undefined) => void;
  selected?: ModelCore;
  id?: string;
  /** Names the control where no form label does (a mount row). */
  ariaLabel?: string;
  disabled?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const [search, setSearch] = useState("");
  const disabled = useDisabled(ownDisabled);
  const [open, setOpen] = useState(false);
  if (disabled && open) { setOpen(false); setSearch(""); }
  const page = usePolling(
    async () => ({ ...await api.modelsPage({ page: 1, page_size: MODEL_PICKER_PAGE_SIZE, q: search }), search }),
    0,
    [search],
  );
  const items = page.data?.items;
  const options = useMemo(() => {
    const modelOption = (model: ModelCore) => {
      const name = model.name || model.source_id;
      const revision = model.revision
        ? t("weightSourceModal.revision", { revision: model.revision })
        : t("weightSourceModal.revisionUnknown");
      const title = `${name} · ${model.source} · ${revision}`;
      return {
        value: model.id,
        title,
        label: (
          <span className="inline-flex min-w-0 items-center gap-1.5" title={title}>
            <span className="truncate">{name}</span>
            <ModelSourceTag source={model.source} />
            <span className="truncate text-fg-muted">{revision}</span>
          </span>
        ),
        model,
      };
    };
    const out = (items ?? []).map(modelOption);
    if (selected && selected.id === value && !out.some((option) => option.value === value)) {
      out.unshift(modelOption(selected));
    }
    return out;
  }, [items, selected, value, t]);
  // No model at all, rather than none matching what was typed.
  const noModels = !search && page.data?.total === 0;
  const chosen = options.find(option => option.value === value);
  // The selected model may be missing from the page. Keep its label, but
  // only offer results from the current search while typing.
  const matches = search
    ? (page.data?.search !== search || page.error ? [] : (items ?? []).map(model => model.id))
    : options.map(option => option.value);
  return (
    <div data-model-picker className="relative min-w-0" aria-busy={page.loading}>
      <Combobox<number> autoHighlight open={open} disabled={disabled} filter={null}
        onOpenChange={next => { setOpen(next && !disabled); if (!next) setSearch(""); }}
        items={matches} value={value ?? null}
        itemToStringLabel={id => options.find(option => option.value === id)?.model.name ?? ""} inputValue={search}
        onInputValueChange={(text, details) => { if (details.reason === "input-change") setSearch(text); }}
        onValueChange={next => { if (next != null && next !== value) onChange?.(next); }}>
        <ComboboxInput {...aria} title={search ? undefined : chosen?.title} id={id} aria-label={ariaLabel} aria-busy={page.loading} disabled={disabled}
          placeholder={chosen ? undefined : t("basic.modelPlaceholder")} triggerAriaLabel={t("common:picker.open")}
          onKeyDown={event => {
            if (event.key === "Tab") return selectOnTab(event, page.loading);
            keepChoiceOnEscape(event);
            if (event.key === "Enter" && (event.nativeEvent.isComposing || event.keyCode === 229 || !matches.length)) {
              event.preventBaseUIHandler();
              event.preventDefault();
            }
          }} className="w-full" />
        {page.loading && <ConsoleIcon.refresh
          aria-hidden
          className="pointer-events-none absolute top-1/2 right-9 size-4 -translate-y-1/2 motion-safe:animate-spin"
        />}
        {chosen && <div
          hidden={!!search}
          data-slot="model-selection"
          className="pointer-events-none hidden:hidden absolute inset-y-0 left-3 right-10 flex items-center overflow-hidden whitespace-nowrap text-body"
        >{chosen.label}</div>}
        <ComboboxContent>
          <ComboboxEmpty>{page.loading ? t("common:picker.loading") : noModels ? (
            <span className="text-fg-muted">{t("basic.noModels")} <Link to="/models">{t("basic.registerModel")}</Link></span>
          ) : t("common:dataTable.empty")}</ComboboxEmpty>
          <ComboboxList>{(modelID: number) => {
            const option = options.find(item => item.value === modelID);
            return option && <ComboboxItem key={modelID} value={modelID}>{modelLabel(option.model)}</ComboboxItem>;
          }}</ComboboxList>
        </ComboboxContent>
      </Combobox>
    </div>
  );
}
