import { useState, type ComponentProps, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Select, SelectTrigger, SelectContent, SelectItem } from "./Select";
import { Button } from "../components/ui/button";
import { useDisabled } from "./DisabledScope";
/** A labeled single choice; clearing is an explicit keyboard-accessible action. */
export function OptionSelect({ options, value, onChange, placeholder, disabled: ownDisabled, clearable, size, ...trigger }: Omit<ComponentProps<typeof SelectTrigger>, "value" | "onChange" | "children"> & {
  options: { value: string; label: ReactNode }[]; value?: string; onChange: (value: string) => void;
  placeholder?: string; disabled?: boolean; clearable?: boolean; size?: ComponentProps<typeof Select>["size"];
}) {
  const { t } = useTranslation("common");
  const disabled = useDisabled(ownDisabled);
  const [open, setOpen] = useState(false);
  // Locked while its list is open: the list goes, and does not come back by itself.
  if (disabled && open) setOpen(false);
  return <div className="flex min-w-0 items-center gap-1">
    <Select value={value ?? ""} onValueChange={(next) => { if (next !== value) onChange(next); }} disabled={disabled} size={size} open={open} onOpenChange={setOpen}>
      <SelectTrigger {...trigger} placeholder={placeholder} wrapperClassName="min-w-0 flex-1" className={`min-w-0 w-full ${trigger.className ?? ""}`} />
      <SelectContent>{options.map(option => <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>)}</SelectContent>
    </Select>
    {clearable && !disabled && value && <Button variant="ghost" size="sm" onClick={() => onChange("")}>{t("actions.remove")}</Button>}
  </div>;
}
