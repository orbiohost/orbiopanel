// Path helpers for the file manager. Paths are relative to the account's
// home: "" is the home itself, folders are joined with "/". The agent does
// the real checks; these only keep the UI from sending obvious mistakes.

export const MAX_EDIT_BYTES = 5 * 1024 * 1024

export function joinPath(dir: string, name: string): string {
  return dir ? `${dir}/${name}` : name
}

export function parentPath(p: string): string {
  const i = p.lastIndexOf("/")
  return i < 0 ? "" : p.slice(0, i)
}

export function baseName(p: string): string {
  return p.slice(p.lastIndexOf("/") + 1)
}

/** Breadcrumb steps for a folder: each with its name and full path. */
export function crumbs(p: string): { name: string; path: string }[] {
  if (!p) return []
  const parts = p.split("/")
  return parts.map((name, i) => ({ name, path: parts.slice(0, i + 1).join("/") }))
}

/** Normalises a folder path from the URL; anything odd means the home. */
export function cleanDir(raw: string | null | undefined): string {
  if (!raw) return ""
  const parts = raw.split("/").filter((s) => s !== "" && s !== ".")
  if (parts.some((s) => s === "..")) return ""
  return parts.join("/")
}

const encoder = new TextEncoder()

/** Why a new name is not usable, or null. */
export function nameProblem(name: string): "empty" | "slash" | "dots" | "too_long" | "control" | null {
  if (name.trim() === "") return "empty"
  if (name.includes("/") || name.includes("\\")) return "slash"
  if (name === "." || name === "..") return "dots"
  if (encoder.encode(name).length > 255) return "too_long"
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(name)) return "control"
  return null
}

export function formatMode(mode: number): string {
  return (mode & 0o7777).toString(8).padStart(3, "0")
}

/** Parses an octal permission string such as "644" or "0755"; null if invalid. */
export function parseMode(s: string): number | null {
  const t = s.trim()
  if (!/^0?[0-7]{3}$/.test(t)) return null
  return parseInt(t, 8)
}

/** rwx form of the permission bits, e.g. "rw-r--r--". */
export function modeString(mode: number): string {
  const bits = "rwxrwxrwx"
  let out = ""
  for (let i = 0; i < 9; i++) out += mode & (1 << (8 - i)) ? bits.charAt(i) : "-"
  return out
}

export function isZip(name: string): boolean {
  return name.toLowerCase().endsWith(".zip")
}

/** A name for a new archive of the given entries. */
export function archiveName(names: string[], existing: Set<string>): string {
  const stem = names.length === 1 && names[0] ? names[0].replace(/\.[^.]*$/, "") || names[0] : "archive"
  let candidate = `${stem}.zip`
  for (let i = 2; existing.has(candidate); i++) candidate = `${stem}-${i}.zip`
  return candidate
}

/** A folder name to unpack an archive into. */
export function extractName(zipName: string, existing: Set<string>): string {
  const stem = zipName.replace(/\.zip$/i, "") || "archive"
  let candidate = stem
  for (let i = 2; existing.has(candidate); i++) candidate = `${stem}-${i}`
  return candidate
}
