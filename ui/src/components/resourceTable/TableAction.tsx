import { forwardRef, type ComponentPropsWithoutRef } from "react";
import { Link } from "react-router-dom";
import { useIcon } from "../../lib/icon-context";
import { Button } from "../ui/button";
import { MenuItem, type MenuItemProps } from "../ui/menu-item";
import { Tooltip } from "../ui/tooltip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { DisabledReason } from "../../ui-kit/DisabledReason";

type Props = Omit<ComponentPropsWithoutRef<typeof Button>, "children" | "variant" | "size" | "iconOnly"> & {
  label: string;
  icon?: keyof typeof ConsoleIcon | "down" | typeof ConsoleIcon.edit;
  danger?: boolean;
  hint?: string;
  href?: string;
  /** A console page the action opens. */
  to?: string;
  download?: boolean;
};

function BusyIcon() {
  const Loader = useIcon("loader");
  return <Loader aria-hidden size={16} className="animate-spin" />;
}

/** Forward trigger events and the anchor ref for dropdowns and confirmations. */
export const TableAction = forwardRef<HTMLButtonElement, Props>(function TableAction(
  { label, icon, hint, danger = icon === "delete", href, to, download, disabled, ...props }, ref,
) {
  const Icon = icon === "down" ? ConsoleIcon.chevronDown : typeof icon === "string" ? ConsoleIcon[icon] : icon;
  const order = icon === "up" || icon === "down";
  const content = props["aria-busy"] ? <BusyIcon /> : Icon ? <Icon size={16} aria-hidden /> : label;
  const button = (
    <Button ref={ref} type={href || to ? undefined : "button"} size="sm" variant={order ? "secondary" : Icon ? "ghost" : "link"}
      iconOnly={!!Icon} aria-label={label} asChild={!!(href || to)} disabled={disabled}
      className={danger ? "text-fg-danger hover:text-fg-danger" : Icon ? "text-fg-muted" : "text-body font-normal text-fg-brand"}
      {...props}>
      {to ? <Link to={to}>{content}</Link> : href ? <a href={href} download={download}>{content}</a> : content}
    </Button>
  );
  // An enclosing DisabledReason already supplies the tooltip and guards activation.
  if (props["aria-disabled"] && !props["aria-busy"]) return button;
  // Preserve native disabled semantics, including for a popover trigger.
  if (disabled && hint && !props.loading) return (
    <DisabledReason reason={order || !Icon ? `${label} · ${hint}` : hint}>
      <span tabIndex={order ? -1 : 0} className="inline-flex [&_button]:opacity-100" aria-label={label}>{button}</span>
    </DisabledReason>
  );
  return Icon ? <Tooltip content={hint || label}>{button}</Tooltip> : button;
});

/** A disabled menu item ignores pointer events. Give the reason a hover target. */
export function TableMenuItem({ danger, hint, ...item }: MenuItemProps & { danger?: boolean; hint?: string }) {
  const reason = item.disabled ? hint : undefined;
  const entry = <MenuItem {...item} title={reason}
    className={danger ? "text-fg-danger [&_*]:text-fg-danger" : undefined} />;
  return reason ? (
    <DisabledReason reason={reason}>
      <div className="[&_[role=menuitem]]:opacity-100">{entry}</div>
    </DisabledReason>
  ) : entry;
}
