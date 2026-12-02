import { forwardRef, useImperativeHandle, useRef } from "react";
import { Textarea } from "../../components/ui/textarea";

/** What the import dialog does to the editor: select a line, as a problem's place asks. */
export interface AppImportEditorHandle {
  /** Focuses the editor and selects line (1-based), scrolled into view. */
  selectLine: (line: number) => void;
}

// The line height in px (Tailwind leading-5), so the gutter and the text agree.
const LINE_HEIGHT = 20;

/**
 * AppImportEditor is a plain text area with a gutter of line numbers, so a
 * problem's "line 12" can be found. No wrapping: a long line scrolls
 * sideways, which keeps one number per line. Lines with problems are marked.
 */
const AppImportEditor = forwardRef<AppImportEditorHandle, {
  id: string;
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
  placeholder?: string;
  autoFocus?: boolean;
  /** Lines (1-based) a problem points at. */
  errorLines?: number[];
}>(function AppImportEditor({ id, value, onChange, disabled, placeholder, autoFocus, errorLines = [] }, ref) {
  const area = useRef<HTMLTextAreaElement>(null);
  const gutter = useRef<HTMLDivElement>(null);
  const count = Math.max(1, value.split("\n").length);
  useImperativeHandle(ref, () => ({
    selectLine(line) {
      const element = area.current;
      if (!element) return;
      const lines = element.value.split("\n");
      const index = Math.min(Math.max(line, 1), lines.length) - 1;
      const start = lines.slice(0, index).reduce((sum, text) => sum + text.length + 1, 0);
      element.focus();
      element.setSelectionRange(start, start + lines[index].length);
      element.scrollTop = Math.max(0, index * LINE_HEIGHT - element.clientHeight / 2);
      if (gutter.current) gutter.current.scrollTop = element.scrollTop;
    },
  }), []);
  const marked = new Set(errorLines);
  return (
    <div className="flex overflow-hidden rounded-lg border border-input focus-within:ring-1 focus-within:ring-focus-ring">
      <div ref={gutter} aria-hidden="true" data-testid="app-import-gutter" className="h-60 select-none overflow-hidden border-r border-border-subtle bg-surface-base py-2 pl-2 pr-2 text-right font-mono text-label leading-5 text-fg-subtle">
        {Array.from({ length: count }, (_, index) => (
          <div key={index} className={marked.has(index + 1) ? "font-semibold text-fg-danger" : undefined}>{index + 1}</div>
        ))}
      </div>
      <Textarea ref={area} id={id} name="compose" value={value} spellCheck={false} disabled={disabled} placeholder={placeholder} autoFocus={autoFocus}
        variant="ghost" density="compact" wrap="off" rows={10}
        className="h-60 flex-1 resize-none overflow-auto whitespace-pre rounded-none font-mono leading-5 focus-visible:ring-0"
        onScroll={(event) => { if (gutter.current) gutter.current.scrollTop = event.currentTarget.scrollTop; }}
        onChange={(event) => onChange(event.target.value)} />
    </div>
  );
});

export default AppImportEditor;
