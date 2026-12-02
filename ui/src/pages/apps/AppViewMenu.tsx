import type { ReactElement } from "react";
import { Button } from "../../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";

/** One entry of an action menu: its name, what it does, and whether it is destructive (red, listed last under a rule). */
export interface MenuEntry {
  key: string;
  label: string;
  onSelect: () => void;
  danger?: boolean;
  disabled?: boolean;
}

/**
 * ActionMenu is a menu of actions opened by a button: the "more" button
 * (three dots, named by label) by default, or the trigger a caller gives.
 * Entries that destroy something sit last under a rule and are drawn red. A
 * menu with no entries renders nothing.
 */
export default function ActionMenu({ label, entries, trigger, align = "end" }: {
  /** The accessible name of the default trigger. */
  label: string;
  entries: MenuEntry[];
  /** A trigger of the caller's own, e.g. a labelled button. */
  trigger?: ReactElement;
  align?: "start" | "end";
}) {
  if (entries.length === 0) return null;
  const plain = entries.filter((entry) => !entry.danger);
  const danger = entries.filter((entry) => entry.danger);
  const item = (entry: MenuEntry, index: number) => (
    <MenuItem key={entry.key} index={index} label={entry.label} disabled={entry.disabled} onSelect={entry.onSelect}
      className={entry.danger ? "text-fg-danger [&_*]:text-fg-danger" : undefined} />
  );
  return (
    <DropdownMenu>
      <DropdownTrigger render={trigger ?? <Button variant="ghost" size="sm" iconOnly aria-label={label}><ConsoleIcon.more size={16} /></Button>} />
      <DropdownContent align={align}>
        {plain.map((entry, index) => item(entry, index))}
        {plain.length > 0 && danger.length > 0 && <DropdownSeparator />}
        {danger.map((entry, index) => item(entry, plain.length + index))}
      </DropdownContent>
    </DropdownMenu>
  );
}
