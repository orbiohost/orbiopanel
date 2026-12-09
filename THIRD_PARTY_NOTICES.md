# Third-party notices

Orbiopanel includes the following third-party material **copied into this
repository**. Packages installed from npm and Go modules keep their own licence
files; they are listed with exact versions in `pnpm-lock.yaml` and the `go.sum`
files.

| Component                                                                                                                  | Where                                                                   | Licence                   | Copyright                                         |
| -------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- | ------------------------- | ------------------------------------------------- |
| SecLists password lists (derived: filtered, lower-cased, de-duplicated), commit `d768eca266c5332ba677e03db1a7f4b41e4e1eb4` | `apps/api/internal/auth/data/breached12.txt.gz` (see `SOURCE.md` there) | MIT                       | Copyright (c) 2018 Daniel Miessler                |
| shadcn/ui components and `tailwind.css` from shadcn 4.24.1 (modified)                                                      | `packages/ui/src/components/`, `packages/ui/src/styles/shadcn.css`      | MIT                       | Copyright (c) 2023 shadcn                         |
| Tabler Icons "brand-wordpress" outline, from @tabler/icons 3.56.0                                                          | `apps/web/src/components/icons.tsx`                                     | MIT                       | Copyright (c) 2020-2026 Paweł Kuna                |
| Inter typeface (downloaded by `next/font` at build time, served from the panel)                                            | build output                                                            | SIL Open Font License 1.1 | Copyright (c) 2016 The Inter Project Authors      |
| JetBrains Mono typeface (as above)                                                                                         | build output                                                            | SIL Open Font License 1.1 | Copyright 2020 The JetBrains Mono Project Authors |

## MIT License (applies to SecLists, shadcn/ui and Tabler Icons, with the copyright lines above)

```
Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## SIL Open Font License 1.1

The full text is at <https://openfontlicense.org/open-font-license-official-text/>.
The fonts are used unmodified and are not sold on their own.
