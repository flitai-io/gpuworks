import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { EditorView } from "@codemirror/view";
import { tags } from "@lezer/highlight";

// Every colour is a theme variable, so switching the console's theme needs no
// second editor theme and no re-render.
export const editorTheme = EditorView.theme({
  "&": { color: "var(--fg-default)", backgroundColor: "transparent", fontSize: "var(--font-size-body)" },
  "&.cm-focused": { outline: "2px solid var(--focus-ring)", outlineOffset: "-2px" },
  ".cm-scroller": { fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace", lineHeight: "var(--line-height-code)" },
  ".cm-gutters": { color: "var(--fg-muted)", backgroundColor: "transparent", borderRight: "1px solid var(--border-subtle)" },
  ".cm-cursor": { borderLeftColor: "var(--fg-default)" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground": { background: "var(--text-selection)" },
  ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--hover)" },
  ".cm-tooltip": { color: "var(--fg-default)", backgroundColor: "var(--surface-popup)", border: "1px solid var(--border)" },
  ".cm-panels": { color: "var(--fg-default)", backgroundColor: "var(--surface-raised)", borderColor: "var(--border)" },
  ".cm-textfield": { color: "var(--fg-default)", backgroundColor: "var(--surface-floating)", borderColor: "var(--input)" },
  // Reset the base theme's gradients, including the pressed state.
  ".cm-button": { color: "var(--fg-default)", background: "var(--secondary-action)", borderColor: "var(--input)" },
  ".cm-button:hover": { background: "var(--secondary-action-hover)" },
  ".cm-button:active": { background: "var(--secondary-action-active)" },
  ".cm-foldPlaceholder": { color: "var(--fg-default)", backgroundColor: "var(--emphasis)", borderColor: "var(--input)" },
  ".cm-searchMatch, .cm-selectionMatch, .cm-lintRange-active": { color: "var(--fg-default)", backgroundColor: "var(--brand-soft)" },
  ".cm-searchMatch-selected": { color: "var(--fg-on-brand)", backgroundColor: "var(--brand)" },
  ".cm-tooltip-autocomplete ul li[aria-selected], .cm-panel.cm-panel-lint ul [aria-selected]": {
    color: "var(--fg-default)", background: "var(--emphasis)",
  },
});

export const editorHighlighting = syntaxHighlighting(HighlightStyle.define([
  { tag: tags.propertyName, color: "var(--fg-brand)" },
  { tag: tags.string, color: "var(--fg-success)" },
  { tag: [tags.keyword, tags.typeName, tags.labelName], color: "var(--fg-warning)" },
  { tag: [tags.comment, tags.meta], color: "var(--fg-muted)" },
]));
