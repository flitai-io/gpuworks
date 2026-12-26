import { useState } from "react";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../../ui-kit/Select";
import { useDisabled } from "../../ui-kit/DisabledScope";

export type Place<V extends string | number> = { value: V; label: string; disabled?: boolean };

/**
 * One choice among places (storages, nodes, model locations) where some are
 * listed but cannot be chosen; the label says why. OptionSelect has no such option.
 */
export function PlaceSelect<V extends string | number>({ label, value, options, onChange, placeholder, disabled: ownDisabled, className }: {
  label: string;
  value?: V;
  options: readonly Place<V>[];
  onChange: (value: V) => void;
  placeholder?: string;
  disabled?: boolean;
  className?: string;
}) {
  const disabled = useDisabled(ownDisabled);
  const [open, setOpen] = useState(false);
  // Locked while its list is open: the list goes, and does not come back by itself.
  if (disabled && open) setOpen(false);
  return <Select value={value === undefined ? "" : String(value)} disabled={disabled} open={open} onOpenChange={setOpen}
    onValueChange={(next) => { const chosen = options.find((option) => String(option.value) === next); if (chosen && chosen.value !== value && !chosen.disabled) onChange(chosen.value); }}>
    <SelectTrigger aria-label={label} placeholder={placeholder} wrapperClassName={`min-w-0 ${className ?? "w-full"}`} className="w-full min-w-0" />
    <SelectContent>
      {options.map((option) => <SelectItem key={option.value} value={String(option.value)} disabled={option.disabled}>{option.label}</SelectItem>)}
    </SelectContent>
  </Select>;
}
