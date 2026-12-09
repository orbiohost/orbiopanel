`breached12.txt.gz`: lower-cased, de-duplicated passwords of 12–128 characters taken from SecLists
(MIT License, Copyright (c) 2018 Daniel Miessler), commit `d768eca266c5332ba677e03db1a7f4b41e4e1eb4`:

- Passwords/Common-Credentials/xato-net-10-million-passwords-1000000.txt
- Passwords/Common-Credentials/Pwdb_top-1000000.txt
- Passwords/Common-Credentials/100k-most-used-passwords-NCSC.txt

Shorter entries are dropped because the password policy already rejects anything under 12 characters.
Rebuild: `deploy/scripts/build-breached-list.sh`.
