#!/usr/bin/env bash
# Rebuilds apps/api/internal/auth/data/breached12.txt.gz from a pinned SecLists commit.
set -euo pipefail
COMMIT="${1:-d768eca266c5332ba677e03db1a7f4b41e4e1eb4}"
BASE="https://raw.githubusercontent.com/danielmiessler/SecLists/${COMMIT}/Passwords/Common-Credentials"
OUT="$(cd "$(dirname "$0")/../.." && pwd)/apps/api/internal/auth/data/breached12.txt.gz"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
for f in xato-net-10-million-passwords-1000000.txt Pwdb_top-1000000.txt 100k-most-used-passwords-NCSC.txt; do
  curl -fsSL -o "$TMP/$f" "$BASE/$f"
done
cat "$TMP"/*.txt | tr -d '\r' | tr 'A-Z' 'a-z' \
  | LC_ALL=C awk 'length($0)>=12 && length($0)<=128' | LC_ALL=C sort -u \
  | gzip -9 -n > "$OUT"
echo "wrote $OUT"
