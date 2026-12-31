import { useMemo } from "react";
import CodeMirror from "@uiw/react-codemirror";
import { yaml as yamlLanguage } from "@codemirror/lang-yaml";
import { EditorView } from "@codemirror/view";
import { editorHighlighting, editorTheme } from "./editorTheme";

const setup = {
  foldGutter: false, highlightActiveLine: false, highlightActiveLineGutter: false, history: false,
  autocompletion: false, closeBrackets: false, dropCursor: false,
  // Keep the browser's own selection, which already follows the theme.
  drawSelection: false,
};

interface CodeViewerEditorProps {
  text: string;
  label: string;
  yaml: boolean;
  lineNumbers: boolean;
  wrap: boolean;
}

/** The CodeMirror half of CodeViewer, loaded only when code is shown. */
export default function CodeViewerEditor({ text, label, yaml, lineNumbers, wrap }: CodeViewerEditorProps) {
  const extensions = useMemo(() => [
    editorTheme, editorHighlighting,
    // Not editable, so the browser does not make it a tab stop by itself:
    // keyboard users need one to scroll and select.
    EditorView.contentAttributes.of({ "aria-label": label, tabindex: "0" }),
    ...(yaml ? [yamlLanguage()] : []),
    ...(wrap ? [EditorView.lineWrapping] : []),
  ], [label, yaml, wrap]);
  const basicSetup = useMemo(() => ({ ...setup, lineNumbers }), [lineNumbers]);
  return <CodeMirror value={text} readOnly editable={false} indentWithTab={false} theme="none"
    basicSetup={basicSetup} extensions={extensions} />;
}
