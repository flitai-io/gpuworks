import { json } from "@codemirror/lang-json";
import { python } from "@codemirror/lang-python";
import { yaml } from "@codemirror/lang-yaml";
import { linter, lintGutter, type Diagnostic } from "@codemirror/lint";
import type { Extension } from "@codemirror/state";
import CodeMirror, { EditorView } from "@uiw/react-codemirror";
import { useMemo } from "react";
import { useColorScheme } from "../theme";

export type EditorMarker = { line: number; message: string; severity?: "error" | "warning" };

type Props = {
  value: string;
  onChange?: (v: string) => void;
  language: "python" | "yaml" | "json" | "text";
  readOnly?: boolean;
  height?: string;
  minHeight?: string;
  markers?: EditorMarker[];
  ariaLabel: string;
  onFocus?: () => void;
  onBlur?: () => void;
};

/**
 * CodeMirror 6 wrapper. Under vitest (jsdom cannot drive CodeMirror's
 * contenteditable input) it renders a plain textarea with the same label,
 * value and change semantics so RTL tests exercise the surrounding page.
 */
export function CodeEditor({
  value,
  onChange,
  language,
  readOnly,
  height,
  minHeight = "160px",
  markers,
  ariaLabel,
  onFocus,
  onBlur,
}: Props) {
  const scheme = useColorScheme();
  const extensions = useMemo(() => {
    const ext: Extension[] = [EditorView.lineWrapping];
    if (language === "python") ext.push(python());
    if (language === "yaml") ext.push(yaml());
    if (language === "json") ext.push(json());
    if (markers) {
      ext.push(lintGutter());
      ext.push(
        linter(
          (view) =>
            markers
              .filter((m) => m.line >= 1 && m.line <= view.state.doc.lines)
              .map((m): Diagnostic => {
                const l = view.state.doc.line(m.line);
                return { from: l.from, to: l.to, severity: m.severity ?? "error", message: m.message };
              }),
          { delay: 0 },
        ),
      );
    }
    ext.push(EditorView.contentAttributes.of({ "aria-label": ariaLabel }));
    return ext;
  }, [language, markers, ariaLabel]);

  if (import.meta.env.MODE === "test") {
    return (
      <textarea
        aria-label={ariaLabel}
        value={value}
        readOnly={readOnly}
        onChange={(e) => onChange?.(e.target.value)}
        onFocus={onFocus}
        onBlur={onBlur}
        data-markers={markers?.map((m) => m.line).join(",")}
        style={{ width: "100%", minHeight }}
      />
    );
  }
  return (
    <div className="studio-code" onFocus={onFocus} onBlur={onBlur}>
      <CodeMirror
        value={value}
        onChange={onChange}
        readOnly={readOnly}
        editable={!readOnly}
        height={height}
        minHeight={minHeight}
        theme={scheme}
        extensions={extensions}
        basicSetup={{ foldGutter: language !== "text", highlightActiveLine: !readOnly }}
      />
    </div>
  );
}
