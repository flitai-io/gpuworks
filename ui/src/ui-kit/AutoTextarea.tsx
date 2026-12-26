import { forwardRef, useCallback, useId, useImperativeHandle, useLayoutEffect, useRef, useState } from "react";
import { Textarea, type TextareaProps } from "../components/ui/textarea";
import { cn } from "../lib/utils";
import { useDisabled } from "./DisabledScope";

/**
 * AutoTextarea is a text field that is as tall as what is in it, between two
 * numbers of lines, and scrolls past the second. Browsers in support do not
 * all size a field by its content themselves (CSS field-sizing), so its height
 * is measured. With a maxLength and `counted` it says how much is used.
 */
export const AutoTextarea = forwardRef<HTMLTextAreaElement, TextareaProps & { minRows?: number; maxRows?: number; counted?: boolean }>(function AutoTextarea({ minRows = 2, maxRows, counted, disabled: ownDisabled, className, onInput, ...props }, ref) {
  const disabled = useDisabled(ownDisabled);
  const id = useId();
  const [used, setUsed] = useState(String(props.value ?? props.defaultValue ?? "").length);
  const field = useRef<HTMLTextAreaElement>(null);
  useImperativeHandle(ref, () => field.current as HTMLTextAreaElement);
  const fit = useCallback(() => {
    const el = field.current;
    if (!el) return;
    const css = getComputedStyle(el);
    const px = (value: string) => Number.parseFloat(value) || 0;
    const line = px(css.lineHeight) || px(css.fontSize) * 1.5;
    const padding = px(css.paddingTop) + px(css.paddingBottom);
    const border = px(css.borderTopWidth) + px(css.borderBottomWidth);
    // Measured from nothing, the page around it is shorter for a moment and would scroll.
    const around: [Element, number][] = [];
    for (let one = el.parentElement; one; one = one.parentElement) if (one.scrollTop) around.push([one, one.scrollTop]);
    el.style.height = "0px";
    const content = el.scrollHeight - padding;
    const most = maxRows ? maxRows * line : Infinity;
    el.style.height = `${Math.min(Math.max(content, minRows * line), most) + padding + border}px`;
    el.style.overflowY = content > most + 1 ? "auto" : "hidden";
    for (const [one, top] of around) one.scrollTop = top;
    setUsed(el.value.length);
  }, [minRows, maxRows]);
  useLayoutEffect(fit, [fit, props.value]);
  // Another width wraps the text differently: a drawer that opens, a window that is resized.
  useLayoutEffect(() => {
    const el = field.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    let width = el.clientWidth;
    const observer = new ResizeObserver(() => { if (el.clientWidth !== width) { width = el.clientWidth; fit(); } });
    observer.observe(el);
    return () => observer.disconnect();
  }, [fit]);
  const says = counted && props.maxLength != null;
  const area = <Textarea {...props} aria-describedby={[props["aria-describedby"], says && `${id}-used`].filter(Boolean).join(" ") || undefined} ref={field} rows={minRows} disabled={disabled} className={cn("resize-none", className)}
    onInput={(event) => { if (props.value === undefined) fit(); onInput?.(event); }} />;
  if (!says) return area;
  return <div className="w-full min-w-0">{area}
    <div id={`${id}-used`} className="mt-1 text-right text-label tabular-nums text-fg-muted">{used} / {props.maxLength}</div>
  </div>;
});
