import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Combobox, ComboboxClear, ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem, ComboboxList, useComboboxAnchor } from "../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "./comboboxKeys";
import { useDisabled } from "./DisabledScope";
import { Spinner } from "./Spinner";

interface Props {
  "aria-label": string;
  options: { value: string; label: string }[];
  value?: string;
  /** Called with undefined when the choice is cleared. */
  onChange: (value?: string) => void;
  /** The server answers the search: what is typed is handed over and options are its answer. */
  onSearch?: (text: string) => void;
  clearable?: boolean;
  loading?: boolean;
  disabled?: boolean;
  placeholder?: string;
  emptyText?: string;
  className?: string;
  /** For a list wider than a narrow field. */
  popupClassName?: string;
}

/**
 * SearchSelect chooses one value from a list narrowed by typing. What is typed
 * is only a search: leaving the field or Escape shows the choice again, and
 * only the clear button or picking an option changes it.
 */
export default function SearchSelect({ options, value, onChange, onSearch, clearable = false, loading = false, disabled: ownDisabled, placeholder, emptyText, className, popupClassName, "aria-label": label }: Props) {
  const { t } = useTranslation("common");
  const disabled = useDisabled(ownDisabled);
  const anchor = useComboboxAnchor();
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState<string | null>(null);
  // Locked while in use: the list goes, and does not come back by itself.
  if (disabled && (open || typed !== null)) { setOpen(false); setTyped(null); }
  // What the owner was last told is typed, so each search reaches it once.
  const handed = useRef("");
  const hand = (text: string) => { if (text !== handed.current) { handed.current = text; onSearch?.(text); } };
  useEffect(() => { if (disabled) hand(""); }, [disabled]);
  const input = useRef<HTMLInputElement>(null);

  const labelOf = (key: string) => options.find((option) => option.value === key)?.label ?? key;
  const chosen = value === undefined ? "" : labelOf(value);
  const query = (typed ?? "").trim().toLowerCase();
  const shown = onSearch || !query ? options : options.filter((option) => option.label.toLowerCase().includes(query));
  const search = (text: string) => { setTyped(text); hand(text); };
  const endSearch = () => { setTyped(null); hand(""); };

  return (
    <Combobox<string>
      autoHighlight
      items={shown.map((option) => option.value)}
      filter={null}
      disabled={disabled}
      value={value ?? null}
      itemToStringLabel={labelOf}
      onValueChange={(next, details) => {
        // Emptying the text to type another name also reports null; it is no choice.
        if (next === null && details.reason !== "clear-press") return;
        endSearch();
        if ((next ?? undefined) !== value) onChange(next ?? undefined);
      }}
      inputValue={typed ?? chosen}
      onInputValueChange={(next, details) => {
        if (details.reason !== "input-change") return;
        // An input method's unfinished text is no search yet.
        if ((details.event as InputEvent).isComposing) setTyped(next); else search(next);
      }}
      open={open}
      onOpenChange={(next, details) => {
        setOpen(next);
        if (!next) endSearch();
        // Opened by its button or a key: the shown choice is selected, so typing replaces it.
        else if (details.reason !== "input-change") input.current?.select();
      }}
    >
      <div ref={anchor} className={className}>
        <ComboboxInput
          ref={input}
          className="w-full"
          aria-label={label}
          aria-busy={loading || undefined}
          title={typed === null && chosen ? chosen : undefined}
          placeholder={placeholder}
          disabled={disabled}
          triggerAriaLabel={t("picker.open")}
          onClick={(event) => { if (typed === null) event.currentTarget.select(); }}
          onCompositionEnd={(event) => search(event.currentTarget.value)}
          onKeyDown={(event) => {
            if (event.key === "Tab") return selectOnTab(event, loading);
            keepChoiceOnEscape(event);
            if (event.key !== "Enter") return;
            if (event.nativeEvent.isComposing || event.keyCode === 229) {
              event.preventBaseUIHandler();
              return;
            }
            // Enter picks or opens; it never submits the form around the field.
            event.preventDefault();
            if (loading && open) event.preventBaseUIHandler();
            else if (!open) { setOpen(true); event.currentTarget.select(); }
            // Base UI auto-highlights only after typing. With an empty search,
            // keep the selected item, or take the first if none was selected.
            else if (!query && !event.currentTarget.getAttribute("aria-activedescendant") && shown.length) {
              event.preventBaseUIHandler();
              setOpen(false);
              endSearch();
              if (value === undefined) onChange(shown[0].value);
            }
          }}
        >
          {/* In the tab order, for the field has no other way to clear by keyboard. */}
          {clearable && !disabled && value !== undefined && <ComboboxClear tabIndex={0} aria-label={t("picker.clear")} className="mr-1" />}
        </ComboboxInput>
      </div>
      <ComboboxContent anchor={anchor} className={popupClassName}>
        <ComboboxEmpty>{loading ? <Spinner label={t("picker.loading")} /> : emptyText ?? t("dataTable.empty")}</ComboboxEmpty>
        <ComboboxList>
          {shown.map((option) => <ComboboxItem key={option.value} value={option.value} title={option.label}>{option.label}</ComboboxItem>)}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  );
}
