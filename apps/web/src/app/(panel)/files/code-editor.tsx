"use client"

import { closeBrackets, closeBracketsKeymap } from "@codemirror/autocomplete"
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands"
import { bracketMatching, HighlightStyle, indentOnInput, syntaxHighlighting } from "@codemirror/language"
import { highlightSelectionMatches, search, searchKeymap } from "@codemirror/search"
import { Compartment, EditorState } from "@codemirror/state"
import { drawSelection, EditorView, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view"
import { tags } from "@lezer/highlight"
import { getNonce } from "get-nonce"
import { useEffect, useEffectEvent, useRef } from "react"

import { languageOf, loadLanguage } from "./languages"

// Colours come from the design tokens that check-contrast.py verifies
// against the background in both themes, so highlighting never drops
// text below 4.5:1.
const highlight = HighlightStyle.define([
  { tag: [tags.keyword, tags.operatorKeyword, tags.modifier, tags.controlKeyword], color: "var(--primary)" },
  { tag: [tags.string, tags.special(tags.string), tags.regexp], color: "var(--success)" },
  { tag: [tags.number, tags.bool, tags.null, tags.atom], color: "var(--warning)" },
  { tag: [tags.comment, tags.meta], color: "var(--muted-foreground)", fontStyle: "italic" },
  { tag: [tags.tagName, tags.typeName, tags.className, tags.heading], color: "var(--info)" },
  { tag: [tags.attributeName, tags.propertyName], color: "var(--info)" },
  { tag: tags.invalid, color: "var(--destructive)" },
  { tag: tags.strong, fontWeight: "bold" },
  { tag: tags.emphasis, fontStyle: "italic" },
  { tag: tags.link, textDecoration: "underline" },
])

const theme = EditorView.theme({
  "&": {
    height: "100%",
    color: "var(--foreground)",
    backgroundColor: "var(--background)",
    border: "1px solid var(--input)",
    borderRadius: "var(--radius-md)",
    fontSize: "0.875rem",
  },
  "&.cm-focused": { outline: "2px solid var(--ring)", outlineOffset: "1px" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.6" },
  ".cm-content": { caretColor: "var(--foreground)" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--foreground)" },
  "&.cm-focused .cm-selectionBackground, .cm-selectionBackground, ::selection": {
    backgroundColor: "var(--accent)",
  },
  ".cm-gutters": {
    backgroundColor: "var(--muted)",
    color: "var(--muted-foreground)",
    borderRight: "1px solid var(--border)",
  },
  ".cm-selectionMatch": { backgroundColor: "var(--accent)" },
  "&.cm-focused .cm-matchingBracket": { outline: "1px solid var(--muted-foreground)" },
  ".cm-panels": { backgroundColor: "var(--popover)", color: "var(--popover-foreground)" },
  ".cm-searchMatch": { outline: "1px solid var(--ring)" },
})

/**
 * A code editor (CodeMirror 6). It works under the panel's strict CSP:
 * CodeMirror puts the request's nonce on the one <style> element it adds,
 * and needs no eval. The document is uncontrolled after the first render;
 * changes are reported through onChange.
 */
export default function CodeEditor({
  value,
  fileName,
  label,
  readOnly,
  onChange,
  onSave,
}: {
  value: string
  fileName: string
  label: string
  readOnly: boolean
  onChange: (text: string) => void
  onSave: () => void
}) {
  const parent = useRef<HTMLDivElement>(null)
  const changed = useEffectEvent((text: string) => onChange(text))
  const save = useEffectEvent(() => onSave())
  const initial = useEffectEvent(() => value)

  useEffect(() => {
    if (!parent.current) return
    const language = new Compartment()
    const view = new EditorView({
      parent: parent.current,
      state: EditorState.create({
        doc: initial(),
        extensions: [
          EditorView.cspNonce.of(getNonce() ?? ""),
          lineNumbers(),
          highlightSpecialChars(),
          history(),
          drawSelection(),
          indentOnInput(),
          bracketMatching(),
          closeBrackets(),
          highlightSelectionMatches(),
          search({ top: true }),
          syntaxHighlighting(highlight),
          language.of([]),
          theme,
          EditorState.readOnly.of(readOnly),
          EditorView.editable.of(!readOnly),
          EditorView.contentAttributes.of({
            "aria-label": label,
            spellcheck: "false",
            autocapitalize: "off",
          }),
          keymap.of([
            { key: "Mod-s", preventDefault: true, run: () => (save(), true) },
            ...closeBracketsKeymap,
            ...defaultKeymap,
            ...searchKeymap,
            ...historyKeymap,
            // Tab indents; Escape then Tab moves focus out (CodeMirror's
            // documented escape hatch for keyboard users).
            indentWithTab,
          ]),
          EditorView.updateListener.of((u) => {
            if (u.docChanged) changed(u.state.doc.toString())
          }),
        ],
      }),
    })
    let live = true
    const lang = languageOf(fileName)
    if (lang) {
      void loadLanguage(lang).then((ext) => {
        if (live) view.dispatch({ effects: language.reconfigure(ext) })
      })
    }
    return () => {
      live = false
      view.destroy()
    }
  }, [fileName, label, readOnly])

  return <div ref={parent} className="min-h-0 flex-1" data-testid="code-editor" />
}
