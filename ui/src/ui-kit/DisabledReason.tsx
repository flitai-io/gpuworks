import { cloneElement, useId, useState, type CSSProperties, type KeyboardEvent, type ReactElement, type ReactNode, type SyntheticEvent } from "react";
import { Tooltip } from "../components/ui/tooltip";

type Control = { style?: CSSProperties; "aria-describedby"?: string };
const refuse = (event: SyntheticEvent) => { event.preventDefault(); event.stopPropagation(); };

/**
 * DisabledReason disables the control in it when there is a reason, and says
 * it. A disabled button takes neither hover nor focus, so this one is only
 * marked as disabled: it is reached, read with its name and its reason, and
 * does nothing. Put it around the button itself, not around a menu or a
 * dialog's trigger, which act by handlers of their own.
 */
export function DisabledReason({ reason, children }: { reason?: ReactNode; children: ReactElement<Control> }) {
  const id = useId();
  const [open, setOpen] = useState(false);
  if (!reason) { if (open) setOpen(false); return children; }
  // The open tooltip describes the control itself; until then the hidden text does, so it is read once.
  const described = [children.props["aria-describedby"], !open && id].filter(Boolean).join(" ");
  return <>
    <Tooltip onOpenChange={setOpen} content={<div className="max-w-80 whitespace-pre-line font-normal">{reason}</div>}>
      {cloneElement(children as ReactElement<Record<string, unknown>>, {
        disabled: false, "aria-disabled": true, ...(described && { "aria-describedby": described }), onClick: refuse, onMouseDown: refuse,
        onKeyDown: (event: KeyboardEvent) => { if (event.key === "Enter" || event.key === " ") refuse(event); },
        style: { ...children.props.style, opacity: 0.5, cursor: "not-allowed" },
      })}
    </Tooltip>
    <span id={id} hidden>{reason}</span>
  </>;
}
