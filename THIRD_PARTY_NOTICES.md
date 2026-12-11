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
| xterm.js 6.0.0, changed lines (a patch adding a CSP nonce to its style elements)                                           | `patches/@xterm__xterm@6.0.0.patch`                                     | MIT                       | Copyright (c) 2017-2019, The xterm.js authors     |

## MIT License (applies to SecLists, shadcn/ui, Tabler Icons and xterm.js, with the copyright lines above)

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

## Software in the site image

The site image built by `make images` (`deploy/images/ols/Dockerfile`) is not
part of this repository, but it is what the panel runs for every hosting
account. It contains, unmodified:

| Component                               | How it gets in                    | Licence                     |
| --------------------------------------- | --------------------------------- | --------------------------- |
| Ubuntu 24.04 base image                 | `FROM`, pinned by digest          | Various (Ubuntu packages)   |
| OpenLiteSpeed 1.9.5                     | LiteSpeed's apt repository        | GPL-3.0                     |
| LSPHP 8.3, 8.4, 8.5, 8.6 and extensions | LiteSpeed's apt repository        | PHP License 3.01 and others |
| WP-CLI 3.0.1                            | release download, checksum-pinned | MIT                         |
| supercronic 0.2.52                      | release download, checksum-pinned | MIT                         |

Their licence texts are in the image under `/usr/share/doc` (apt packages) or
come with their releases. Anyone who publishes the image must ship these
notices and offer OpenLiteSpeed's source as the GPL requires.

## Software in the app runtime image

The Node.js app image built by `make images` (`deploy/images/node/Dockerfile`)
runs every app and its builds. It contains, unmodified:

| Component                                       | How it gets in                               | Licence                                        |
| ----------------------------------------------- | -------------------------------------------- | ---------------------------------------------- |
| Ubuntu 24.04 base image                         | `FROM`, pinned by digest                     | Various (Ubuntu packages)                      |
| Git, OpenSSH client, build-essential, Python 3  | Ubuntu's apt repository                      | GPL-2.0, BSD, GPL-3.0 with GCC exception, PSF  |
| Node.js 22.24.0, 24.24.0 and 26.15.0 (with npm) | nodejs.org release download, checksum-pinned | MIT (bundled dependencies: their own licences) |
| Corepack 0.37.0                                 | npm tarball, checksum-pinned                 | MIT                                            |

Their licence texts are in the image under `/usr/share/doc` (apt packages) and
`/opt/node/<version>/LICENSE` (Node.js and what it bundles).

The Python app image (`deploy/images/python/Dockerfile`) contains, unmodified:

| Component                                                        | How it gets in                                             | Licence                                                                          |
| ---------------------------------------------------------------- | ---------------------------------------------------------- | -------------------------------------------------------------------------------- |
| Ubuntu 24.04 base image                                          | `FROM`, pinned by digest                                   | Various (Ubuntu packages)                                                        |
| Git, OpenSSH client, build-essential and development headers     | Ubuntu's apt repository                                    | GPL-2.0, BSD, GPL-3.0 with GCC exception, LGPL-2.1 and others                    |
| CPython 3.11.18, 3.12.16, 3.13.18, 3.14.11 and 3.15.3 (with pip) | python-build-standalone 20261208 download, checksum-pinned | PSF-2.0 (bundled libraries: their own licences, in each build's `share/` folder) |

The Ruby app image (`deploy/images/ruby/Dockerfile`) contains, unmodified:

| Component                                                  | How it gets in                                        | Licence                                                                      |
| ---------------------------------------------------------- | ----------------------------------------------------- | ---------------------------------------------------------------------------- |
| Ubuntu 24.04 base image                                    | `FROM`, pinned by digest                              | Various (Ubuntu packages)                                                    |
| Git, OpenSSH client, build-essential, headers and tzdata   | Ubuntu's apt repository                               | GPL-2.0, BSD, GPL-3.0 with GCC exception, LGPL-2.1, public domain and others |
| Ruby 3.3.14, 3.4.13 and 4.0.10 (with RubyGems and Bundler) | compiled from ruby-lang.org tarballs, checksum-pinned | Ruby licence or BSD-2-Clause (bundled gems: their own licences)              |

## Programs the panel runs but does not ship

These run as separate programs from their official images, pinned by digest,
and are not linked into or distributed with the panel:

| Component                                   | Used for                           | Licence                                       |
| ------------------------------------------- | ---------------------------------- | --------------------------------------------- |
| restic 0.19.1 (`restic/restic`)             | account backups                    | BSD-2-Clause                                  |
| PowerDNS Authoritative 5.1.7                | DNS hosting (dev container)        | GPL-2.0                                       |
| ClamAV 1.5.5 (`clamav/clamav`)              | malware scans                      | GPL-2.0                                       |
| Versity S3 Gateway 1.12.0                   | S3 backup tests (dev container)    | Apache-2.0                                    |
| CrowdSec 1.8.3 (`cscli`)                    | ban decisions (dev container)      | MIT                                           |
| Roundcube 1.7.7 (`roundcube/roundcubemail`) | webmail, run as a separate program | GPL-3.0 with exceptions for skins and plugins |

The mail server uses Ubuntu 24.04's own packages, run as separate programs and
configured by `deploy/mail/setup.sh`: Postfix 3.8 (IPL-1.0 or EPL-2.0), Dovecot
2.3 (MIT and LGPL-2.1), Rspamd 3.8 (Apache-2.0) and Redis 7.0 (BSD-3-Clause).

The usage charts use Recharts 3 (MIT) and its d3 modules (ISC, BSD-3-Clause),
installed from npm with their own licence files.

## SIL Open Font License 1.1

The full text is at <https://openfontlicense.org/open-font-license-official-text/>.
The fonts are used unmodified and are not sold on their own.
