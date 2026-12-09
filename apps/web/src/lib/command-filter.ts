// Ranking for the command palette (passed to cmdk's `filter`). Works on the
// translated label plus keywords, so "dns", "zone" or "डोमेन" all find the
// DNS page. Returns 0 to hide an item; higher scores sort first.

function normalize(s: string): string {
  return s.normalize("NFKC").toLocaleLowerCase().trim()
}

export function commandScore(value: string, search: string, keywords: string[] = []): number {
  const q = normalize(search)
  if (!q) return 1
  const words = q.split(/\s+/)
  const hay = [value, ...keywords].map(normalize)
  let total = 0
  for (const w of words) {
    let best = 0
    for (const h of hay) {
      if (h === w) best = Math.max(best, 1)
      else if (h.startsWith(w)) best = Math.max(best, 0.9)
      else if (h.split(/[\s/-]+/).some((part) => part.startsWith(w))) best = Math.max(best, 0.8)
      else if (h.includes(w)) best = Math.max(best, 0.6)
    }
    if (best === 0) return 0 // every word must match something
    total += best
  }
  return total / words.length
}
