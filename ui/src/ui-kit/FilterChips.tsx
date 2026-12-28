import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";

export type FilterChip<V extends string> = { value: V; label: ReactNode; count?: number };

/**
 * FilterChips is a row of filter buttons above a list (model
 * capability, task type). Zeron's small control size: 28px high, 12px text,
 * so the row reads as a filter and not as page actions; the chosen one is
 * the active state, a count follows the label in the subtle colour.
 */
export function FilterChips<V extends string>(props: {
  items: FilterChip<V>[]; label: string; className?: string;
  /** Optional action, e.g. "Show more", that wraps with the choices. */
  children?: ReactNode;
} & (
  | { multiple?: false; value: V | ""; onChange: (value: V) => void }
  | { multiple: true; value: V[]; onChange: (values: V[]) => void; allLabel?: ReactNode }
)) {
  const { items, label, className } = props;
  return (
    <div role="group" aria-label={label} className={`flex flex-wrap items-center gap-1.5${className ? ` ${className}` : ""}`}>
      {props.multiple && props.allLabel && <Button variant="tertiary" size="sm" active={!props.value.length}
        aria-pressed={!props.value.length} className={props.value.length ? undefined : "text-fg-brand"}
        onClick={() => props.onChange([])}>{props.allLabel}</Button>}
      {items.map((item) => {
        const selected = props.multiple ? props.value.includes(item.value) : item.value === props.value;
        const toggle = () => {
          if (!props.multiple) return props.onChange(item.value);
          props.onChange(selected ? props.value.filter(key => key !== item.value) : [...props.value, item.value]);
        };
        return (
          <Button key={item.value} variant="tertiary" size="sm" active={selected} aria-pressed={selected}
            className={selected ? "text-fg-brand" : undefined} onClick={toggle}>
            {item.label}
            {item.count != null && <span className="ml-0.5 tabular-nums text-fg-subtle">{item.count}</span>}
          </Button>
        );
      })}
      {props.children}
    </div>
  );
}
