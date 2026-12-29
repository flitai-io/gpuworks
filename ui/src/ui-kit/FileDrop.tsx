import { useEffect, useRef, useState, type ReactNode } from "react";
import { cn } from "../lib/utils";
import { ConsoleIcon } from "./consoleIcons";
import { useDisabled } from "./DisabledScope";

const holdsFiles = (event: { dataTransfer: DataTransfer | null }) => Array.from(event.dataTransfer?.types ?? []).includes("Files");

/**
 * FileDrop takes one file, dropped on it or chosen from the system's window.
 * The whole area is the button. While it is on the page a file dropped beside
 * it does nothing, where a browser would leave the page to open the file.
 * A folder is not taken. For a field in a form, use FileUpload.
 */
export function FileDrop({ title, hint, disabled: ownDisabled, onFile, className }: {
  title: string; hint?: ReactNode; disabled?: boolean; onFile: (file: File) => void; className?: string;
}) {
  const disabled = useDisabled(ownDisabled);
  const input = useRef<HTMLInputElement>(null);
  // Moving over the text inside leaves one element and enters another.
  const depth = useRef(0);
  const [over, setOver] = useState(false);
  const leave = () => { depth.current = 0; setOver(false); };
  if (disabled && over) leave();
  useEffect(() => {
    const stay = (event: DragEvent) => { if (holdsFiles(event)) event.preventDefault(); };
    window.addEventListener("dragover", stay);
    window.addEventListener("drop", stay);
    return () => { window.removeEventListener("dragover", stay); window.removeEventListener("drop", stay); };
  }, []);
  return <div className={cn("min-w-0", className)}
    onDragEnter={(event) => { if (!holdsFiles(event)) return; event.preventDefault(); depth.current += 1; if (!disabled) setOver(true); }}
    onDragOver={(event) => { if (!holdsFiles(event)) return; event.preventDefault(); event.dataTransfer.dropEffect = disabled ? "none" : "copy"; }}
    onDragLeave={(event) => { if (!holdsFiles(event)) return; depth.current -= 1; if (depth.current <= 0) leave(); }}
    onDrop={(event) => {
      if (!holdsFiles(event)) return;
      event.preventDefault();
      leave();
      const file = event.dataTransfer.files[0];
      const folder = event.dataTransfer.items?.[0]?.webkitGetAsEntry?.()?.isDirectory;
      if (file && !folder && !disabled) onFile(file);
    }}>
    <button type="button" disabled={disabled} onClick={() => input.current?.click()} data-over={over || undefined}
      className="flex w-full cursor-pointer flex-col items-center gap-1 rounded-lg border border-dashed border-input bg-surface-raised px-4 py-6 text-center text-body text-fg-default outline-none transition-colors hover:border-input-hover focus-visible:border-focus-ring focus-visible:ring-2 focus-visible:ring-focus-ring/25 disabled:cursor-not-allowed disabled:opacity-50 data-over:border-focus-ring data-over:bg-hover">
      <ConsoleIcon.upload size={28} className="text-fg-brand" aria-hidden="true" />
      <span className="max-w-full font-medium [overflow-wrap:anywhere]">{title}</span>
      {hint != null && <span className="max-w-full text-label text-fg-muted [overflow-wrap:anywhere]">{hint}</span>}
    </button>
    <input ref={input} type="file" hidden disabled={disabled} aria-label={title} onChange={(event) => {
      const file = event.target.files?.[0];
      // Reset the native picker so selecting the same file fires again.
      event.target.value = "";
      if (file) onFile(file);
    }} />
  </div>;
}
