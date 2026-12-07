# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
[security advisories](https://github.com/betulaydurmuss/railyard/security/advisories/new)
rather than a public issue.

## What railyard runs

railyard is a scheduler: running the commands in its configuration is its
whole job, with the rights of the user that starts it. Treat the
configuration file like a crontab.

- Commands are started directly, without a shell, unless a station sets
  `"shell": true`. Arguments are never assembled from anything but the
  configuration.
- Each command runs in its own process group (on Unix) so that a timeout
  or a cancel stops everything it started.
- Output is kept in memory up to 64 KiB per attempt and written to
  `trips.jsonl` in the data directory with mode 0600. Do not print secrets
  from a station if that file is shared.

## The panel

- It listens on `127.0.0.1:8746`. Because the panel can dispatch and cancel
  trips, an address outside loopback needs `-listen-any` **and** a token
  (`-token` or `$RAILYARD_TOKEN`); railyard refuses to start without one.
- API requests must carry the token as a bearer header or a `token` query
  parameter, compared in constant time. `/healthz` is the only open route.
- Every request that changes something is a `POST` that must carry the
  `X-Railyard-Action` header. A browser does not send a custom header with a
  cross-site request without a preflight that railyard never grants, so
  another page cannot press the panel's buttons.
- `-read-only` turns those requests off entirely; the panel then only watches.
- The page is served under a strict content security policy: scripts and
  styles come from the binary itself, nothing inline, no third-party hosts.
- The panel never edits the configuration and cannot add a command. It can
  only start lines that are already configured.
