# Configuration

A railyard network is one JSON file. Unknown keys are rejected, so a typo
never quietly turns a setting off, and `railyard check` lists every
problem at once.

```json
{
  "name": "home lab",
  "timezone": "Europe/Istanbul",
  "max_parallel": 4,
  "defaults": {"timeout": "10m", "retries": 1, "backoff": "5s", "dir": "/srv/jobs", "env": {"STAGE": "prod"}},
  "lines": [ ... ]
}
```

| Key | Meaning | Default |
|---|---|---|
| `name` | Shown in the panel's header | `railyard` |
| `timezone` | IANA zone the schedules are read in | `UTC` |
| `max_parallel` | Stations running at once across every line | `4` |
| `defaults` | Station settings used where a station leaves them out | see below |

## Lines

```json
{
  "id": "deploy",
  "name": "Deploy",
  "color": "#00a650",
  "schedule": "30 2 * * mon-fri",
  "follows": ["build"],
  "overlap": "queue",
  "paused": false,
  "stations": [ ... ]
}
```

| Key | Meaning |
|---|---|
| `id` | Lowercase letters, digits and dashes, up to 40 characters. Trip ids are `<id>-<number>`. |
| `name` | Display name; the id when left out. |
| `color` | `#rrggbb` for the map; a palette colour when left out. |
| `schedule` | When the line departs. Optional: a line may only follow others or be dispatched by hand. |
| `follows` | Lines whose arrival departs this one. Only a trip that arrives cleanly departs its followers. Lines may not follow each other in a loop. |
| `overlap` | What a departure does while the previous trip is still in service: `skip` (recorded as a trip that did not run) or `queue` (up to 5 wait). |
| `paused` | Start suspended. Scheduled and following departures pass; dispatching by hand still works. |

### Schedules

Five fields, `minute hour day-of-month month day-of-week`, with lists
(`1,15`), ranges (`9-17`), steps (`*/10`, `5-50/5`) and names (`jan`,
`mon-fri`). Sunday is `0` or `7`. When both day fields are restricted, a
day matches if either does, as in classic cron.

Macros: `@hourly`, `@daily` (`@midnight`), `@weekly`, `@monthly`,
`@yearly` (`@annually`), and `@every <duration>` (`@every 90s`, at least one
second), which keeps a fixed rhythm aligned to the Unix epoch so a restart
does not shift it.

Wall-clock times that a daylight-saving change skips are not run that day;
times it repeats run once. Departures missed while railyard was not running
are not made up.

## Stations

```json
{"id": "test", "name": "Unit tests", "run": ["go", "test", "./..."], "after": ["fetch"],
 "timeout": "5m", "retries": 2, "backoff": "10s", "dir": "./app", "env": {"CGO_ENABLED": "0"},
 "allow_failure": false}
```

| Key | Meaning |
|---|---|
| `run` | The command and its arguments, started directly. |
| `shell` | Run `run[0]` as a script through `/bin/sh -c` (or `cmd /C` on Windows). |
| `after` | Stations that must pass first. Stations with nothing in common run side by side. |
| `timeout` | Per attempt. The process group is asked to stop, then killed five seconds later. |
| `retries` | Extra attempts after a failure, 0 to 10. |
| `backoff` | Wait before the first retry; it doubles for each further one, up to five minutes. |
| `dir`, `env` | Working directory and extra environment. `env` is merged over `defaults.env`. |
| `allow_failure` | The line carries on past this station when it fails, and the trip still counts as arrived. |

Every command also receives `RAILYARD_TRIP`, `RAILYARD_LINE`,
`RAILYARD_STATION` and `RAILYARD_ATTEMPT`.

When a station fails, the stations that wait for it are skipped; branches
that do not depend on it carry on. The trip is then recorded as failed
and does not depart its followers.
