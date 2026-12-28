import { forwardRef, useRef, useLayoutEffect, useId, useState, type CSSProperties, type ReactNode } from "react";
import { Input, type InputProps } from "../components/ui/input";
import { InputGroup, InputGroupAddon, InputGroupInput } from "../components/ui/input-group";
import { cn } from "../lib/utils";
import { ConsoleIcon } from "./consoleIcons";
import { useDisabled } from "./DisabledScope";
export type NumberInputProps = Omit<InputProps, "value" | "onChange" | "type" | "min" | "max" | "step" | "style"> & {
  style?: CSSProperties;
  value?: number | null; onChange?: (value: number | null) => void;
  min?: number; max?: number; step?: number; precision?: number;
  /** Numeric origin when a placeholder stands for a dictionary value. */
  emptyStepBase?: number;
  /** What the number counts, inside the field after it: GiB, seconds. */
  unit?: ReactNode;
  /** What the number is, inside the field before it, where a label above has no room. */
  lead?: ReactNode;
};
// Add in decimal units so a step never introduces binary tails, even for exponent notation.
function decimalParts(value: number) {
  const [digits, exponent = "0"] = String(value).split("e");
  const fraction = digits.split(".")[1]?.length ?? 0;
  return { units: BigInt(digits.replace(".", "")), power: Number(exponent) - fraction };
}

function stepped(value: number, step: number, count: number) {
  const a = decimalParts(value);
  const b = decimalParts(step);
  const power = Math.min(a.power, b.power);
  const units = a.units * 10n ** BigInt(a.power - power) + BigInt(count) * b.units * 10n ** BigInt(b.power - power);
  return Number(`${units}e${power}`);
}

/**
 * Bounds come from the caller's dictionary. Out-of-range text is a draft until blur or Enter.
 * The step is for the arrows alone: a browser would hold back a form over a number between two steps.
 */
export const NumberInput = forwardRef<HTMLInputElement, NumberInputProps>(function NumberInput({ value, onChange, min, max, step = 1, emptyStepBase = 0, precision, onBlur, onKeyDown, disabled: ownDisabled, unit, lead, className, style, size, "aria-describedby": describedBy, ...props }, ref) {
  const disabled = useDisabled(ownDisabled);
  const id = useId();
  const [draft, setDraft] = useState(value == null ? "" : String(value));
  // What is typed stays as it is typed while it says the value: "1.0" on the way from 1.05 to 1.02.
  useLayoutEffect(() => { setDraft((typed) => value == null ? "" : typed !== "" && Number(typed) === value ? typed : String(value)); }, [value]);
  const [uncontrolled, setUncontrolled] = useState<number | null>(null);
  // An owner that clears its value to undefined clears what was typed before it.
  useLayoutEffect(() => { setUncontrolled(null); }, [value]);
  const current = value === undefined ? uncontrolled : value;
  const report = (next: number | null) => {
    if (next === current) return;
    if (value === undefined) setUncontrolled(next);
    onChange?.(next);
  };
  const clamp = (number: number) => Math.min(max ?? Infinity, Math.max(min ?? -Infinity, number));
  const commit = (number: number) => {
    const bounded = clamp(number);
    // Intl rounds decimal ties away from zero, including 8.45 at one decimal place.
    let next = precision === undefined ? bounded : Number(new Intl.NumberFormat("en-US", {
      useGrouping: false, maximumFractionDigits: precision,
    }).format(bounded));
    if (precision !== undefined && clamp(next) !== next) {
      // Like rc-input-number, truncate if rounding crosses a fractional bound.
      const { units, power } = decimalParts(bounded);
      const truncated = units / 10n ** BigInt(-power - precision);
      next = Number(`${truncated}e-${precision}`);
    }
    if (!Number.isFinite(next)) return;
    report(next);
    // A controlled owner may reject the edit or already hold the boundary.
    // An accepted change synchronizes via the layout effect before paint.
    setDraft(value === undefined ? String(next) : value == null ? "" : String(value));
  };
  const [composition, setComposition] = useState<string | null>(null);
  const edit = (raw: string) => {
    const text = raw.replaceAll("。", ".").replace(/[\s,]/g, "");
    // Keep partial decimals and exponents editable without reporting them as clears.
    if (!/^[+-]?(?:\d+\.?\d*|\.\d*)(?:[eE][+-]?\d*)?$/.test(text) && !/^[+-]?$/.test(text)) return;
    setDraft(text);
    if (text === "") report(null);
    else {
      const number = Number(text);
      if (Number.isFinite(number) && clamp(number) === number) report(number);
    }
  };
  const settle = () => {
    if (disabled || props.readOnly) return;
    if (draft === "" || !Number.isFinite(Number(draft))) {
      setDraft(current == null ? "" : String(current));
      return;
    }
    commit(Number(draft));
  };
  const move = (count: number) => commit(stepped(current ?? emptyStepBase, step, count));
  const grouped = unit != null || lead != null;
  const Control = grouped ? InputGroupInput : Input;
  const described = [describedBy, lead != null && `${id}-lead`, unit != null && `${id}-unit`].filter(Boolean).join(" ") || undefined;
  // A native number can step on wheel. A decimal text field leaves scrolling to the page.
  const input = <Control {...props} ref={ref} size={size} disabled={disabled} type="text" inputMode="decimal"
    role="spinbutton" aria-valuenow={current ?? undefined} aria-valuemin={min} aria-valuemax={max}
    min={min} max={max} step={step} value={composition ?? draft} aria-describedby={described}
    {...(!grouped && { className, style })}
    onCompositionStart={(event) => { setComposition(event.currentTarget.value); props.onCompositionStart?.(event); }}
    onCompositionEnd={(event) => {
      setComposition(null);
      edit(event.currentTarget.value);
      props.onCompositionEnd?.(event);
    }}
    onChange={(event) => {
      if (composition !== null || (event.nativeEvent as InputEvent).isComposing) setComposition(event.currentTarget.value);
      else if (!event.currentTarget.validity.badInput) edit(event.currentTarget.value);
    }}
    onKeyDown={(event) => {
      if (composition !== null || event.nativeEvent.isComposing || event.keyCode === 229) return onKeyDown?.(event);
      if (event.key === "Enter") settle();
      if ((event.key === "ArrowUp" || event.key === "ArrowDown") && !event.currentTarget.readOnly && !disabled) {
        event.preventDefault();
        const direction = event.key === "ArrowUp" ? 1 : -1;
        move(direction * (event.shiftKey ? 10 : 1));
      }
      onKeyDown?.(event);
    }}
    onBlur={(event) => { settle(); onBlur?.(event); }} />;
  const arrows = !disabled && !props.readOnly && <StepButtons move={move}
    atMin={current != null && min != null && current <= min}
    atMax={current != null && max != null && current >= max} />;
  if (!grouped) return <span className="number-field flex min-w-0 items-stretch">{input}{arrows}</span>;
  return <InputGroup size={size ?? undefined} style={style} className={cn("number-field", disabled && "pointer-events-none opacity-50 [&_input]:opacity-100", className)}>
    {lead != null && <InputGroupAddon align="inline-start" id={`${id}-lead`}>{lead}</InputGroupAddon>}
    {input}
    {arrows}
    {unit != null && <InputGroupAddon align="inline-end" id={`${id}-unit`}>{unit}</InputGroupAddon>}
  </InputGroup>;
});

// Keep each repeat tied to the last render accepted by the owner.
function StepButtons({ move, atMin, atMax }: { move: (count: number) => void; atMin: boolean; atMax: boolean }) {
  const [held, setHeld] = useState(0);
  const latest = useRef(move);
  useLayoutEffect(() => { latest.current = move; });
  const blocked = held > 0 ? atMax : atMin;
  useLayoutEffect(() => {
    if (!held) return;
    const stop = () => setHeld(0);
    if (blocked) return stop();
    const repeat = () => {
      timer = setTimeout(repeat, 80);
      latest.current(held);
    };
    let timer = setTimeout(repeat, 400);
    window.addEventListener("pointerup", stop, true);
    window.addEventListener("pointercancel", stop, true);
    window.addEventListener("blur", stop);
    return () => {
      clearTimeout(timer);
      window.removeEventListener("pointerup", stop, true);
      window.removeEventListener("pointercancel", stop, true);
      window.removeEventListener("blur", stop);
    };
  }, [held, blocked]);

  function focusInput(button: HTMLButtonElement) {
    button.closest(".number-field")?.querySelector<HTMLInputElement>("input")?.focus();
  }

  return <span aria-hidden="true" className="number-arrows grid shrink-0 grid-rows-2 self-stretch overflow-hidden border-l border-input">
    {[1, -1].map(direction => <button key={direction} type="button" tabIndex={-1}
      disabled={direction > 0 ? atMax : atMin}
      className="flex min-h-0 touch-none select-none items-center justify-center text-fg-muted enabled:hover:bg-hover enabled:hover:text-fg-brand disabled:opacity-40"
      onPointerDown={event => {
        if (event.button > 0 || event.currentTarget.disabled) return;
        event.preventDefault();
        const button = event.currentTarget;
        // Touch pointers otherwise keep implicit capture when moved outside.
        if (button.hasPointerCapture?.(event.pointerId)) button.releasePointerCapture(event.pointerId);
        focusInput(button);
        setHeld(direction);
        move(direction);
      }}
      onPointerLeave={() => setHeld(0)}
      onClick={event => {
        event.preventDefault();
        if (event.detail === 0) {
          focusInput(event.currentTarget);
          move(direction);
        }
      }}>
      <ConsoleIcon.chevronDown className={cn("pointer-events-none size-3", direction > 0 && "rotate-180")} />
    </button>)}
  </span>;
}
