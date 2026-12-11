import type { Extension } from "@codemirror/state"

/** The languages the editor highlights, chosen by file name. */
export type EditorLanguage =
  "php" | "html" | "css" | "javascript" | "typescript" | "json" | "markdown" | "xml" | "yaml"

const byExtension: Record<string, EditorLanguage> = {
  php: "php",
  phtml: "php",
  inc: "php",
  html: "html",
  htm: "html",
  css: "css",
  scss: "css",
  js: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  jsx: "javascript",
  ts: "typescript",
  tsx: "typescript",
  json: "json",
  md: "markdown",
  markdown: "markdown",
  xml: "xml",
  svg: "xml",
  yml: "yaml",
  yaml: "yaml",
}

/** The language for a file name, or null for plain text. */
export function languageOf(name: string): EditorLanguage | null {
  const dot = name.lastIndexOf(".")
  if (dot <= 0) return null
  return byExtension[name.slice(dot + 1).toLowerCase()] ?? null
}

/** Loads a language's grammar on demand, so each file pulls in only its own. */
export async function loadLanguage(lang: EditorLanguage): Promise<Extension> {
  switch (lang) {
    case "php":
      return (await import("@codemirror/lang-php")).php()
    case "html":
      return (await import("@codemirror/lang-html")).html()
    case "css":
      return (await import("@codemirror/lang-css")).css()
    case "javascript":
      return (await import("@codemirror/lang-javascript")).javascript({ jsx: true })
    case "typescript":
      return (await import("@codemirror/lang-javascript")).javascript({ jsx: true, typescript: true })
    case "json":
      return (await import("@codemirror/lang-json")).json()
    case "markdown":
      return (await import("@codemirror/lang-markdown")).markdown()
    case "xml":
      return (await import("@codemirror/lang-xml")).xml()
    case "yaml":
      return (await import("@codemirror/lang-yaml")).yaml()
  }
}
