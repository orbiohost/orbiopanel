Deliberately insecure examples, one or more per rule in `/.semgrep.yml`.
`deploy/scripts/semgrep-selftest.py` copies them to a temporary folder (as
`.go` / `.tsx`), scans them, and fails unless **every** rule fires, so a rule
that silently stops matching after an upgrade breaks CI. They are stored as
`.txt` so no compiler, linter or scanner treats them as real code.
