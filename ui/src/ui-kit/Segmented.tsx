import { useDisabled } from "./DisabledScope";
import { Tabs, TabsList, TabItem } from "./Tabs";
export function Segmented({ value, onChange, options, label }: {
  value: string; onChange: (value: string) => void; label: string;
  options: { value: string; label: string; disabled?: boolean }[];
}) {
  const locked = useDisabled();
  return <Tabs value={value} onValueChange={onChange} variant="segment"><TabsList aria-label={label}>
    {options.map((option) => <TabItem key={option.value} {...option} disabled={locked || option.disabled} />)}
  </TabsList></Tabs>;
}
