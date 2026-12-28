import { createContext, useContext, type ReactNode } from "react";

const Disabled = createContext(false);

/**
 * DisabledScope disables the ui-kit controls inside it that hold a form's
 * value, as a locked part of a form or a form the viewer may only read.
 * What narrows a list (FilterChips, SearchField) is not one of them, and a
 * plain Zeron button or input takes its own disabled. An inner scope cannot
 * enable what an outer one disabled.
 */
export function DisabledScope({ disabled, children }: { disabled: boolean; children: ReactNode }) {
  const outer = useContext(Disabled);
  return <Disabled.Provider value={outer || disabled}>{children}</Disabled.Provider>;
}

/** Whether a control is disabled: by its own prop, or by the scope around it. */
export function useDisabled(own?: boolean): boolean {
  const scope = useContext(Disabled);
  return own || scope;
}
