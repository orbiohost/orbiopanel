#!/usr/bin/env python3
"""Fail if any source file contains Unicode bidirectional control characters.

These can make code render differently from how it compiles ("Trojan Source",
CVE-2021-42574). Tests that need them must write them as escapes (\\u202E).
Usage: python3 deploy/scripts/check-bidi.py [root]
"""

import pathlib
import sys

BIDI = set(range(0x202A, 0x202F)) | set(range(0x2066, 0x206A)) | {0x200E, 0x200F, 0x061C}
SUFFIXES = {".go", ".ts", ".tsx", ".js", ".mjs", ".json", ".sql", ".proto", ".md", ".yaml", ".yml", ".sh", ".py", ".css"}
SKIP_DIRS = {"node_modules", ".git", ".next", ".turbo", "dist", "coverage", "playwright-report", "test-results"}


def main() -> int:
    root = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else ".")
    bad = 0
    for path in sorted(root.rglob("*")):
        if path.suffix not in SUFFIXES or SKIP_DIRS.intersection(path.parts) or not path.is_file():
            continue
        text = path.read_text(encoding="utf-8", errors="replace")
        for lineno, line in enumerate(text.splitlines(), 1):
            hits = sorted({f"U+{ord(c):04X}" for c in line if ord(c) in BIDI})
            if hits:
                print(f"{path}:{lineno}: bidi control character {', '.join(hits)}")
                bad += 1
    if bad:
        print(f"{bad} line(s) with bidi control characters; escape them.", file=sys.stderr)
        return 1
    print("no bidi control characters found")
    return 0


if __name__ == "__main__":
    sys.exit(main())
