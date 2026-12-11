#!/usr/bin/env python3
"""Makes @xterm/xterm's <style> elements carry the page's CSP nonce.

xterm.js adds <style> elements with changing content (theme colours, cell
sizes) and has no option for a nonce, so the panel's strict CSP would block
them. This rewrites every `X.createElement("style")` in the ES module build
(lib/xterm.mjs, the one bundlers use) to

    Object.assign(X.createElement("style"), {nonce: globalThis.__xtermCspNonce || ""})

The terminal component sets globalThis.__xtermCspNonce from get-nonce before
creating a Terminal. See patches/README.md for how to regenerate the patch.

Usage: xterm-csp-nonce.py <directory from `pnpm patch @xterm/xterm@VERSION`>
"""
import re
import sys

PATTERN = re.compile(r'([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*)\.createElement\("style"\)')
EXPECTED = 3  # style elements in @xterm/xterm 6.0.0: viewport, dimensions, theme


def main() -> None:
    path = sys.argv[1].rstrip("/") + "/lib/xterm.mjs"
    with open(path, encoding="utf-8") as f:
        src = f.read()
    out, n = PATTERN.subn(
        lambda m: f'Object.assign({m.group(1)}.createElement("style"),{{nonce:globalThis.__xtermCspNonce||""}})', src
    )
    if n != EXPECTED:
        sys.exit(f"expected {EXPECTED} style elements, found {n}: check the new version by hand")
    with open(path, "w", encoding="utf-8") as f:
        f.write(out)
    print(f"patched {n} style elements in {path}")


if __name__ == "__main__":
    main()
