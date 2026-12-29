import { useTranslation } from "react-i18next";
import { createContext, forwardRef, useContext, useEffect, useRef, useState, type KeyboardEvent } from "react";
import type { BaseUIEvent } from "@base-ui/react/types";
import {
  Select as ZeronSelect, SelectTrigger as ZeronTrigger, SelectContent as ZeronContent, SelectItem as ZeronItem,
  type SelectProps, type SelectTriggerProps, type SelectContentProps, type SelectItemProps,
} from "../components/ui/select";

export * from "../components/ui/select";

const awaitingFocus = Symbol("arrow navigation");
type ArrowChoice = typeof awaitingFocus | string | undefined;

const Keyboard = createContext<{
  open: boolean;
  show: () => void;
  arrow: React.RefObject<ArrowChoice>;
  accept: (value: string) => void;
} | null>(null);

export function Select({ open, defaultOpen, onOpenChange, value, defaultValue, onValueChange, ...props }: SelectProps) {
  const [localOpen, setOpen] = useState(defaultOpen ?? false);
  const [localValue, setValue] = useState(defaultValue ?? "");
  const arrow = useRef<ArrowChoice>(undefined);
  const expanded = open ?? localOpen;
  const selected = value ?? localValue;
  // A controlled parent can close the list without an onOpenChange event.
  useEffect(() => {
    if (!expanded) arrow.current = undefined;
  }, [expanded]);
  function changeOpen(next: boolean) {
    if (open === undefined) setOpen(next);
    onOpenChange?.(next);
  }
  function changeValue(next: string) {
    if (value === undefined) setValue(next);
    onValueChange?.(next);
  }
  function accept(next: string) {
    if (expanded && arrow.current === next && !props.disabled && next !== selected) changeValue(next);
  }
  return <Keyboard.Provider value={{ open: expanded, show: () => changeOpen(true), arrow, accept }}>
    <ZeronSelect {...props} open={expanded} onOpenChange={changeOpen} value={selected} onValueChange={changeValue} />
  </Keyboard.Provider>;
}

export const SelectTrigger = forwardRef<HTMLButtonElement, SelectTriggerProps>(function SelectTrigger(
  { onKeyDown, ...props }, ref,
) {
  const keyboard = useContext(Keyboard)!;
  const { t } = useTranslation("controls");
  return <ZeronTrigger {...props} placeholder={props.placeholder === undefined ? t("select") : props.placeholder} ref={ref} onKeyDown={(event: BaseUIEvent<KeyboardEvent<HTMLButtonElement>>) => {
    onKeyDown?.(event);
    if (keyboard.open || event.defaultPrevented || event.currentTarget.disabled ||
        event.ctrlKey || event.metaKey || event.altKey || !/^\p{L}$/u.test(event.key)) return;
    event.preventBaseUIHandler();
    if (!event.nativeEvent.isComposing && event.keyCode !== 229) keyboard.show();
  }} />;
});

export const SelectContent = forwardRef<HTMLDivElement, SelectContentProps>(function SelectContent(
  { onKeyDown, onKeyDownCapture, onPointerMoveCapture, ...props }, ref,
) {
  const { arrow, open } = useContext(Keyboard)!;
  return <ZeronContent {...props} ref={ref}
    onKeyDown={(event: BaseUIEvent<KeyboardEvent<HTMLDivElement>>) => {
      onKeyDown?.(event);
      // Focus leaves the list a frame after it closes; a letter typed meanwhile must not commit a value.
      if (!open && event.key.length === 1) event.preventBaseUIHandler();
    }}
    onKeyDownCapture={event => {
      onKeyDownCapture?.(event);
      if (event.key !== "Tab" && event.key !== "Shift")
        arrow.current = !event.defaultPrevented && (event.key === "ArrowDown" || event.key === "ArrowUp")
          ? awaitingFocus : undefined;
    }}
    onPointerMoveCapture={event => {
      onPointerMoveCapture?.(event);
      arrow.current = undefined;
    }}
  />;
});

export const SelectItem = forwardRef<HTMLDivElement, SelectItemProps>(function SelectItem(
  { onKeyDown, onFocus, ...props }, ref,
) {
  const { arrow, accept } = useContext(Keyboard)!;
  return <ZeronItem {...props} ref={ref} onFocus={event => {
    onFocus?.(event);
    arrow.current = arrow.current === awaitingFocus ? props.value : undefined;
  }} onKeyDown={event => {
    onKeyDown?.(event);
    // Leave focus traversal and closing on focus-out to the non-modal list.
    if (event.key === "Tab" && !event.defaultPrevented && !props.disabled) accept(props.value);
  }} />;
});
