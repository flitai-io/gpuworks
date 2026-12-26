import { forwardRef } from "react";
import { Switch as ZeronSwitch, type SwitchProps } from "../components/ui/switch";
import { cn } from "../lib/utils";

export type { SwitchProps, SwitchLabelVisibility } from "../components/ui/switch";

export const Switch = forwardRef<HTMLDivElement, SwitchProps>(function Switch(
  { className, onClick, onPointerDown, ...props }, ref,
) {
  return <ZeronSwitch {...props} ref={ref} className={cn("w-fit max-w-full px-0", className)}
    onClick={event => {
      onClick?.(event);
      if (event.target === event.currentTarget) event.preventDefault();
    }}
    onPointerDown={event => {
      onPointerDown?.(event);
      if (event.defaultPrevented) return;
      const { target, currentTarget: row, pointerId } = event;
      const control = target instanceof Element && target.closest('[data-slot="switch-control"], [data-slot="switch-label"]');
      if (!control) {
        event.preventDefault();
        return;
      }
      // Zeron captures on the row after this callback. Keep the follow-up
      // click on the pressed control while drag events bubble to the row.
      queueMicrotask(() => {
        if (row.hasPointerCapture?.(pointerId)) control.setPointerCapture(pointerId);
      });
    }}
  />;
});
