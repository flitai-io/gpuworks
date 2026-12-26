import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../components/ui/input-group";
import { ConsoleIcon } from "./consoleIcons";

const SearchIcon = ConsoleIcon.search;
const ClearIcon = ConsoleIcon.close;

/**
 * SearchField is the search box of a list. With settle, what is typed is
 * handed over once typing rests that many milliseconds, or at once on Enter
 * or when it is cleared: for a search the server answers. The browser's own
 * clear button is hidden, for the group has one.
 */
export function SearchField({ label, value, onChange, settle = 0 }: {
  /** Names the fields it looks in; the placeholder and the accessible name. */
  label: string;
  value: string;
  onChange: (value: string) => void;
  settle?: number;
}) {
  const { t } = useTranslation("common");
  const [typed, setTyped] = useState(value);
  const input = useRef<HTMLInputElement>(null);
  const handed = useRef(value);
  const report = useRef(onChange);
  report.current = onChange;
  // The owner changed the search itself, e.g. cleared it together with the filters.
  useEffect(() => { if (value !== handed.current) { handed.current = value; setTyped(value); } }, [value]);
  const hand = (next: string) => { if (next !== handed.current) { handed.current = next; report.current(next); } };
  useEffect(() => {
    if (!settle || typed.trim() === handed.current) return;
    const timer = setTimeout(() => hand(typed.trim()), settle);
    return () => clearTimeout(timer);
  }, [typed, settle]);
  const type = (next: string) => { setTyped(next); if (!settle || next === "") hand(next); };
  return <InputGroup className="w-72 max-w-full" role="search">
    <InputGroupAddon><SearchIcon size={16} aria-hidden="true" /></InputGroupAddon>
    <InputGroupInput ref={input} type="search" className="[&::-webkit-search-cancel-button]:hidden" value={typed} placeholder={label} aria-label={label} onChange={(event) => type(event.target.value)}
      onKeyDown={(event) => { if (settle && event.key === "Enter" && !event.nativeEvent.isComposing) hand(typed.trim()); }} />
    {typed && <InputGroupAddon align="inline-end">
      <InputGroupButton iconOnly className="[&_svg]:size-4!" aria-label={t("picker.clear")} onClick={() => { type(""); input.current?.focus(); }}><ClearIcon /></InputGroupButton>
    </InputGroupAddon>}
  </InputGroup>;
}
