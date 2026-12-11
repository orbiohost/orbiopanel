# Docker settings for Orbiopanel servers

Each hosting account runs in its own container on its own Docker network
(SECURITY.md). Docker's built-in address pools hold only about 30 networks,
so with the defaults a server stops creating accounts at about 30: the job
fails with "The server has no network addresses left for another account".

`daemon.json` gives Docker one range for all its networks, split into small
blocks: `10.89.0.0/16` in `/28` blocks is 4,096 networks, with 14 addresses
each (an account container needs one).

## Install

1. Check that `10.89.0.0/16` is not used by the server's own networks
   (`ip route`) or by networks it must reach (a cloud VPC, a VPN). If it is,
   pick another private range and change `base`.
2. Merge the setting into `/etc/docker/daemon.json` (create it if missing),
   then restart Docker: `sudo systemctl restart docker`.
3. Networks created before the change keep their addresses. On a new server
   nothing else is needed.

Restarting Docker stops every container, so on a server already hosting
sites do it in a maintenance window.

## Development

Docker Desktop: Settings → Docker Engine, add the same
`"default-address-pools"` entry to the JSON there, then Apply & restart.
