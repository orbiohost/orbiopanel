# Patched dependencies

pnpm applies these at install time (`pnpm.patchedDependencies` in the root
`package.json`). Each patch is pinned to one exact version.

## `@xterm/xterm@6.0.0.patch`: CSP nonce on xterm's style elements

**Why.** xterm.js adds three `<style>` elements with content that changes at
run time (viewport scrollbar, cell dimensions, theme). It has no option to put
a CSP nonce on them, so the panel's production CSP (`style-src-elem 'self'
'nonce-…'`, no `'unsafe-inline'`) blocks them and the terminal renders
broken. PLAN.md §14.6 rules out loosening the CSP for it, so the patch makes
each of them carry the request's nonce instead:

```js
Object.assign(X.createElement("style"), { nonce: globalThis.__xtermCspNonce || "" })
```

`apps/web/src/app/(panel)/terminal/xterm-terminal.tsx` sets
`globalThis.__xtermCspNonce` from get-nonce before it creates a terminal.

**Size.** Only two lines of `lib/xterm.mjs` change, but they are long
minified lines, so the patch file is large. It is generated, not written by
hand: review it by regenerating it (below) and comparing.

**Guard.** `apps/web/src/test/xterm-csp.test.ts` fails if the installed xterm
has any `<style>` element without the nonce, or if bundlers would load a
different build.

**Regenerate** (for example after upgrading xterm):

```sh
pnpm patch @xterm/xterm@<version> --ignore-existing   # prints a directory
python3 patches/xterm-csp-nonce.py <that directory>   # refuses if the count changed
pnpm patch-commit <that directory>
```

Drop the patch when xterm.js gains a nonce option of its own.
