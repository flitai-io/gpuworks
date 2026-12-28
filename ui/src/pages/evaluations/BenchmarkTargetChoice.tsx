import { useRef, useState, type AriaAttributes, type Ref } from "react";
import { useTranslation } from "react-i18next";
import { Combobox, ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem, ComboboxList } from "../../components/ui/combobox";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { keepChoiceOnEscape, selectOnTab } from "../../ui-kit/comboboxKeys";

// The deployment, origin and model each keep their selection while searching.
// With a remote search the server owns filtering, including pinned options.
export function BenchmarkTargetChoice<T extends string | number>({
	options, value, onChange, onSearch, label, id, ref, loading, onBlur,
	"aria-required": required, "aria-invalid": invalid, "aria-describedby": describedBy,
}: Pick<AriaAttributes, "aria-required" | "aria-invalid" | "aria-describedby"> & {
	options: { value: T; label: string; disabled?: boolean }[];
	value?: T;
	onChange: (next: T) => void;
	onSearch?: (query: string) => void;
	label: string;
	id: string;
	ref?: Ref<HTMLInputElement>;
	loading?: boolean;
	onBlur?: () => void;
}) {
	const { t } = useTranslation("common");
	const [query, setQuery] = useState<string>();
	const selected = options.find(option => option.value === value)?.label ?? String(value ?? "");
	const shown = onSearch || !query ? options : options.filter(item => item.label.toLowerCase().includes(query.toLowerCase()));
	const highlighted = useRef<T | undefined>(undefined);
	const firstEnabled = useRef<HTMLDivElement>(null);
	const first = shown.find(item => !item.disabled);
	return <Combobox<T> autoHighlight onItemHighlighted={key => { highlighted.current = key; }} items={shown.map(item => item.value)} filter={null}
		value={value ?? null} onValueChange={next => { if (next != null) onChange(next); }}
		inputValue={query ?? selected} itemToStringLabel={key => options.find(item => item.value === key)?.label ?? String(key)}
		onInputValueChange={(text, details) => {
			if (details.reason === "input-change") { setQuery(text); onSearch?.(text); }
		}}
		onOpenChange={open => {
			if (!open) { setQuery(undefined); if (query) onSearch?.(""); }
		}}>
		<ComboboxInput id={id} aria-required={required} aria-invalid={invalid} aria-describedby={describedBy} ref={ref} aria-label={label} triggerAriaLabel={label} aria-busy={loading}
			onFocus={event => event.currentTarget.select()}
			onBlur={() => {
				// Backspace can empty the search without ever opening the list.
				if (!query?.trim()) setQuery(undefined);
				onBlur?.();
			}}
			onClick={event => { if (query === undefined) event.currentTarget.select(); }}
			onKeyDown={event => {
				if (event.key === "Tab") return selectOnTab(event, loading);
				keepChoiceOnEscape(event);
				if (event.key !== "Enter") return;
				if (event.nativeEvent.isComposing || event.keyCode === 229) {
					event.preventBaseUIHandler();
					return;
				}
				if (!first) {
					event.preventBaseUIHandler();
					event.preventDefault();
				} else if (query && shown[0]?.disabled && !shown.some(item => item.value === highlighted.current && !item.disabled)) {
					// Auto-highlight can land on a disabled first result. Keep explicit arrow choices.
					event.preventBaseUIHandler();
					event.preventDefault();
					firstEnabled.current?.click();
				}
			}}>
			{loading && <ConsoleIcon.refresh aria-hidden="true" className="size-4 animate-spin text-fg-muted" />}
		</ComboboxInput>
		<ComboboxContent>
			<ComboboxEmpty>{t("dataTable.empty")}</ComboboxEmpty>
			<ComboboxList>{shown.map(item => <ComboboxItem ref={item === first ? firstEnabled : undefined} key={item.value} value={item.value} disabled={item.disabled}>{item.label}</ComboboxItem>)}</ComboboxList>
		</ComboboxContent>
	</Combobox>;
}
