import { forwardRef, useRef, useState, type AriaAttributes, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
  Combobox, ComboboxChip, ComboboxChips, ComboboxChipsInput, ComboboxClear, ComboboxContent, ComboboxEmpty,
  ComboboxGroup, ComboboxItem, ComboboxLabel, ComboboxList, useComboboxAnchor,
} from "../components/ui/combobox";
import type { ControlSize } from "../lib/tokens/control-size";
import { keepChoiceOnEscape, selectOnTab } from "./comboboxKeys";
import { ConsoleIcon } from "./consoleIcons";
import { useDisabled } from "./DisabledScope";
import { Spinner } from "./Spinner";

export type MultiSelectOption = { value: string; label: string; /** Shown after the label in the list, not in the chip. */ detail?: ReactNode; disabled?: boolean };
export type MultiSelectGroup = { label: string; options: MultiSelectOption[] };

type Props = {
  value?: string[];
  onChange?: (value: string[]) => void;
  options?: readonly (MultiSelectOption | MultiSelectGroup)[];
  /** Lets the user add values the list does not have: Enter, a separator or leaving the field adds what was typed. */
  allowCreate?: boolean;
  /** Characters that end a value while typing or pasting; for allowCreate. */
  separators?: readonly string[];
  /** The options are still being read. */
  loading?: boolean;
  placeholder?: string;
  disabled?: boolean;
  clearable?: boolean;
  size?: ControlSize;
  className?: string;
  id?: string;
  name?: string;
  onBlur?: () => void;
  "aria-label"?: string;
} & Pick<AriaAttributes, "aria-labelledby" | "aria-invalid" | "aria-describedby" | "aria-required">;

const isGroup = (entry: MultiSelectOption | MultiSelectGroup): entry is MultiSelectGroup => "options" in entry;

function split(text: string, separators: readonly string[]): string[] {
  return separators.reduce<string[]>((parts, separator) => parts.flatMap((part) => part.split(separator)), [text]);
}

/**
 * MultiSelect chooses several values from a list that is all in the page,
 * searched by label; with allowCreate it also takes values the list does not
 * have. A list searched on the server is NodePicker's case.
 *
 * It works as a form control (value/onChange, id and aria attributes on its
 * input; the ref is the input, so a form can focus it).
 */
export const MultiSelect = forwardRef<HTMLInputElement, Props>(function MultiSelect({
  value: given = [], onChange, options = [], allowCreate = false, separators = [], loading = false, placeholder, disabled: ownDisabled, clearable = true, size = "md", className, onBlur,
  // The input holds the search, never the value, so it does not take the field's name.
  name: _name, ...input
}, ref) {
  const { t } = useTranslation("common");
  const disabled = useDisabled(ownDisabled);
  const anchor = useComboboxAnchor();
  const popup = useRef<HTMLDivElement>(null);
  const [text, setText] = useState("");
  const [open, setOpen] = useState(false);
  // Locked while in use: the list goes with what was not yet added, and does not come back by itself.
  if (disabled && (open || text)) { setOpen(false); setText(""); }
  const highlighted = useRef<string | undefined>(undefined);
  const value = [...new Set(given)];
  // Two edits can come before the parent hands the first one back.
  const latest = useRef(value);
  latest.current = value;
  const emit = (next: string[]) => { latest.current = next; onChange?.(next); };

  // A value listed twice is offered once, where it comes first.
  const known = new Map<string, MultiSelectOption>();
  const first = (option: MultiSelectOption) => !known.has(option.value) && Boolean(known.set(option.value, option));
  const offered = options
    .map((entry) => isGroup(entry) ? { ...entry, options: entry.options.filter(first) } : first(entry) ? entry : null)
    .filter((entry) => entry !== null);
  const labelOf = (key: string) => known.get(key)?.label ?? key;
  const query = text.trim();
  // What was typed comes first, so Enter adds exactly it and not a longer
  // value that happens to contain it.
  const typed = allowCreate && query && !known.get(query)?.disabled ? known.get(query) ?? { value: query, label: query } : null;
  const matches = (option: MultiSelectOption) => option.value !== typed?.value && option.label.toLowerCase().includes(query.toLowerCase());
  const shown = offered
    .map((entry) => isGroup(entry) ? { ...entry, options: entry.options.filter(matches) } : entry)
    .filter((entry) => isGroup(entry) ? entry.options.length > 0 : matches(entry));
  const items = [...(typed ? [typed.value] : []), ...shown.flatMap((entry) => isGroup(entry) ? entry.options.map((option) => option.value) : [entry.value])];
  // With nothing to suggest, a field that takes free text shows no "no data".
  const listed = open && (items.length > 0 || loading || !allowCreate);

  const add = (parts: string[]) => {
    const fresh = [...new Set(parts.map((part) => part.trim()))].filter((part) => part && !known.get(part)?.disabled && !latest.current.includes(part));
    if (fresh.length) emit([...latest.current, ...fresh]);
  };
  const type = (next: string) => {
    highlighted.current = undefined;
    const parts = allowCreate ? split(next, separators) : [next];
    setText(parts.pop() ?? "");
    if (parts.length) add(parts);
  };
  const row = (option: MultiSelectOption) => (
    <ComboboxItem key={option.value} value={option.value} disabled={option.disabled} title={option.label}>
      {option.detail == null ? option.label : (
        <span className="flex flex-wrap items-baseline gap-x-2">
          <span className="max-w-full truncate">{option.label}</span>{" "}
          <span className="max-w-full whitespace-normal wrap-anywhere text-fg-subtle">{option.detail}</span>
        </span>
      )}
    </ComboboxItem>
  );

  return (
    <Combobox<string, true>
      multiple
      autoHighlight
      items={items}
      filter={null}
      size={size}
      disabled={disabled}
      value={value}
      itemToStringLabel={labelOf}
      onValueChange={(next) => { setText(""); emit(next); }}
      onItemHighlighted={(key) => { highlighted.current = key; }}
      inputValue={text}
      onInputValueChange={(next, details) => {
        if (details.reason !== "input-change") return;
        // An input method's unfinished text may hold spaces that end no value.
        if ((details.event as InputEvent).isComposing) setText(next); else type(next);
      }}
      open={listed}
      onOpenChange={(next, details) => {
        setOpen(next);
        if (!next && (!allowCreate || details.reason === "escape-key")) setText("");
      }}
    >
      <ComboboxChips ref={anchor} className={`w-full min-w-0 ${className ?? ""}`} onBlur={(event) => {
        // Moving to a chip, a button of the field or its list is not leaving it.
        if (anchor.current?.contains(event.relatedTarget) || popup.current?.contains(event.relatedTarget)) return;
        if (!disabled && allowCreate && query) add([query]);
        setText("");
        onBlur?.();
      }}>
        {value.map((key) => <ComboboxChip key={key} showRemove={!disabled} removeAriaLabel={t("picker.remove", { name: labelOf(key) })}>{labelOf(key)}</ComboboxChip>)}
        <ComboboxChipsInput
          ref={ref}
          {...input}
          data-no-suggestions={open && !listed || undefined}
          placeholder={value.length ? undefined : placeholder}
          onKeyDown={(event) => {
            if (event.key === "Tab") {
              selectOnTab(event, loading);
              // A selected option emits no change. Discard its search fragment before blur.
              if (event.defaultPrevented) setText("");
              return;
            }
            keepChoiceOnEscape(event);
            // With its list closed, Enter opens it; it never submits the form around it.
            if (event.nativeEvent.isComposing || event.keyCode === 229) return;
            if (event.key === "Enter" && !listed) { event.preventDefault(); setOpen(true); }
            // Enter right after typing comes before the list has highlighted anything, so what was
            // typed is added here; a value chosen already stays, where picking it would take it out.
            else if (event.key === "Enter" && typed && (highlighted.current ?? typed.value) === typed.value) {
              event.preventDefault(); event.preventBaseUIHandler(); add([typed.value]); setText("");
            }
            else if (event.key === "Enter" && highlighted.current === undefined) event.preventDefault();
            // Escape drops the text first; the dialog around the field takes the next one.
            else if (event.key === "Escape" && !listed && text) { event.preventDefault(); event.stopPropagation(); setText(""); }
          }}
          onCompositionEnd={(event) => type(event.currentTarget.value)}
          onPaste={(event) => {
            // A one-line input drops line breaks from what is pasted, so read them here.
            const pasted = event.clipboardData.getData("text"), ends = [...separators, "\n", "\r"];
            if (!allowCreate || split(pasted, ends).length < 2) return;
            event.preventDefault();
            const { value: before, selectionStart, selectionEnd } = event.currentTarget;
            add(split(before.slice(0, selectionStart ?? before.length) + pasted + before.slice(selectionEnd ?? before.length), ends));
            setText("");
          }}
        />
        {!value.length && !text && (!allowCreate || known.size > 0 || loading) && (
          <ConsoleIcon.chevronDown aria-hidden size={16} className="pointer-events-none shrink-0 text-fg-muted" />
        )}
        {clearable && !disabled && value.length > 0 && <ComboboxClear aria-label={t("picker.clear")} />}
      </ComboboxChips>
      {/* A press on a heading or the scroll bar leaves the cursor in the field. */}
      <ComboboxContent ref={popup} anchor={anchor} onMouseDown={(event) => event.preventDefault()}>
        <ComboboxEmpty>{loading ? <Spinner label={t("picker.loading")} /> : t("dataTable.empty")}</ComboboxEmpty>
        <ComboboxList>
          {typed && row(typed)}
          {shown.map((entry) => isGroup(entry)
            ? <ComboboxGroup key={entry.label}><ComboboxLabel>{entry.label}</ComboboxLabel>{entry.options.map(row)}</ComboboxGroup>
            : row(entry))}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  );
});
