import type { ReactNode } from "react";
import type { Control } from "react-hook-form";
import type { ComputeContainerDoorState } from "../../../computeContainerApi";
import { FormField } from "../../../ui-kit/form/FormField";
import { Switch } from "../../../ui-kit/Switch";
import DoorStatus from "./DoorStatus";
import type { EntryValues } from "./EntryCard";

/** One way in: the switch, its addresses while it is on, and what became of it. */
export default function EntryFields({ control, name, label, help, on, locked, door, children }: {
  control: Control<EntryValues>;
  name: "ssh" | "http" | "tcp";
  label: string;
  help: string;
  on: boolean;
  locked: boolean;
  door: ComputeContainerDoorState | null;
  children: ReactNode;
}) {
  return (
    <>
      {!locked && (
        <FormField control={control} name={name} label={<span className="sr-only">{label}</span>} description={help}>
          {(binding) => <Switch label={label} checked={binding.value} onCheckedChange={binding.onChange} />}
        </FormField>
      )}
      {!locked && on && <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">{children}</div>}
      {door && <DoorStatus name={label} door={door} />}
    </>
  );
}
