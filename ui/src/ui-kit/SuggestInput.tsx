import { forwardRef, useRef, useState, type AriaAttributes, type ReactNode } from "react";
import { Autocomplete } from "@base-ui/react/autocomplete";
import { useTranslation } from "react-i18next";
import { ComboboxContent, ComboboxEmpty, ComboboxGroup, ComboboxInput, ComboboxItem, ComboboxLabel, ComboboxList } from "../components/ui/combobox";
import { cn } from "../lib/utils";
import { keepChoiceOnEscape, selectOnTab } from "./comboboxKeys";
import { useDisabled } from "./DisabledScope";

export type Suggestion = { value: string; /** What the list shows, when that is more than the value. */ label?: ReactNode; title?: string };
export type SuggestionGroup = { label: string; options: Suggestion[] };

const isGroup = (entry: Suggestion | SuggestionGroup): entry is SuggestionGroup => "options" in entry;

/**
 * SuggestInput is a text field that offers values and takes any other: an
 * image reference, an engine flag. Opened, it offers all of them, whatever it
 * holds; typing narrows them. Zeron has no such field, so Base UI's
 * Autocomplete drives the parts of Zeron's Combobox. For a value that must be
 * one of the list, use OptionSelect.
 */
export const SuggestInput = forwardRef<HTMLInputElement, {
  value?: string | null;
  /** An emptied field is "". */
  onChange?: (value: string) => void;
  options: readonly (Suggestion | SuggestionGroup)[];
  /** The options already answer what is typed (the server searched them). */
  searched?: boolean;
  /** Said in the list while there is nothing to offer; without it no list opens. */
  empty?: ReactNode;
  placeholder?: string; disabled?: boolean; clearable?: boolean; className?: string; id?: string; name?: string; onBlur?: () => void;
} & Pick<AriaAttributes, "aria-label" | "aria-invalid" | "aria-describedby" | "aria-required">>(function SuggestInput({
  value, onChange, options, searched = false, empty, placeholder, disabled: ownDisabled, clearable = false, className, onBlur, ...input
}, ref) {
  const { t } = useTranslation("common");
  const disabled = useDisabled(ownDisabled);
  const text = value ?? "";
  const anchor = useRef<HTMLDivElement>(null), popup = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState(false);
  // Locked while its list is open: the list goes, and does not come back by itself.
  if (disabled && (open || typed)) { setOpen(false); setTyped(false); }

  const query = typed && !searched ? text.trim().toLowerCase() : "";
  const seen = new Set<string>();
  const offer = (option: Suggestion) => {
    if (seen.has(option.value) || !`${option.value} ${typeof option.label === "string" ? option.label : ""}`.toLowerCase().includes(query)) return false;
    return Boolean(seen.add(option.value));
  };
  const shown = options
    .map((entry) => isGroup(entry) ? { ...entry, options: entry.options.filter(offer) } : offer(entry) ? entry : null)
    .filter((entry) => entry !== null && (!isGroup(entry) || entry.options.length > 0)) as (Suggestion | SuggestionGroup)[];
  const listed = open && (shown.length > 0 || empty != null);
  const row = (option: Suggestion) => <ComboboxItem key={option.value} value={option.value} title={option.title ?? option.value}>{option.label ?? option.value}</ComboboxItem>;

  return (
    <Autocomplete.Root<string>
      items={[...seen]}
      mode="none"
      openOnInputClick
      value={text}
      disabled={disabled}
      open={listed}
      // Opened by anything but typing, it offers all of them again.
      onOpenChange={(next, details) => { setOpen(next && !disabled); if (!next || details.reason !== "input-change") setTyped(false); }}
      onValueChange={(next, details) => { setTyped(details.reason === "input-change"); onChange?.(next); }}
    >
      <div ref={anchor} className={cn("w-full min-w-0", className)}
        // With nothing to offer the list was never open, so nothing else says the field was left.
        // Moving to a button of the field or its list is not leaving it.
        onBlur={(event) => {
          if (anchor.current?.contains(event.relatedTarget) || popup.current?.contains(event.relatedTarget)) return;
          setOpen(false); setTyped(false); onBlur?.();
        }}>
      <ComboboxInput ref={ref} {...input} data-no-suggestions={open && !listed || undefined} className="w-full min-w-0" placeholder={placeholder} disabled={disabled}
        // An input method's Enter and Escape end its word; they pick and close nothing.
        onKeyDown={(event) => {
          if (event.nativeEvent.isComposing || event.keyCode === 229) event.preventBaseUIHandler();
          else if (event.key === "Tab") selectOnTab(event);
          else keepChoiceOnEscape(event);
        }}
        showClear={clearable && !disabled && text !== ""} clearAriaLabel={t("picker.clear")} triggerAriaLabel={t("picker.open")} />
      </div>
      {/* A press on a heading or the scroll bar leaves the cursor in the field. */}
      <ComboboxContent ref={popup} onMouseDown={(event) => event.preventDefault()} anchor={anchor} className="max-w-[max(var(--anchor-width),min(92vw,24rem))]">
        <ComboboxEmpty>{empty}</ComboboxEmpty>
        <ComboboxList>
          {shown.map((entry) => isGroup(entry)
            ? <ComboboxGroup key={entry.label}><ComboboxLabel>{entry.label}</ComboboxLabel>{entry.options.map(row)}</ComboboxGroup>
            : row(entry))}
        </ComboboxList>
      </ComboboxContent>
    </Autocomplete.Root>
  );
});
