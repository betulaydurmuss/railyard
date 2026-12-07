<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/wordmark-dark.svg">
    <img src="docs/assets/wordmark-light.svg" alt="railyard" width="440">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/betulaydurmuss/railyard/actions/workflows/ci.yml"><img src="https://github.com/betulaydurmuss/railyard/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
  <a href="https://github.com/betulaydurmuss/railyard/actions/workflows/codeql.yml"><img src="https://github.com/betulaydurmuss/railyard/actions/workflows/codeql.yml/badge.svg" alt="codeql"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.25-00add8" alt="go 1.25"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT"></a>
</p>

railyard is a job scheduler for one machine that treats your jobs as a
transit network. A **line** is a pipeline that departs on a cron schedule,
when another line arrives, or when you dispatch it. Its **stations** are
commands that wait for one another, retry, time out and run side by side
where they can. Every run is a **trip** you can follow live, station by
station, on a network map, a departures board and a train graph.

It is a single binary with no dependencies, a JSON configuration and an
append-only history file.

![Network map](docs/screenshots/network-map.png)

## Why

cron starts commands and forgets them. A CI server is a lot to run for a
handful of nightly jobs. railyard sits in between:

- **Dependencies, not just times.** Stations wait for the stations they
  need; independent ones run in parallel. Lines can depart when another
  line arrives cleanly, so a deploy follows a build.
- **Failure handling that is written down.** Per-station timeouts,
  retries with doubling backoff, steps that may fail, and an overlap
  policy for a departure that comes while the last trip is still running.
- **Something to look at.** Which trips are in service, where they are,
  what failed and why, how long each line usually takes, and whether
  it is getting worse.

## Quick start

```sh
go install github.com/betulaydurmuss/railyard/cmd/railyard@latest

railyard serve -demo                     # an invented network, panel on http://127.0.0.1:8746/
railyard check railyard.json             # validate a configuration
railyard next railyard.json              # the upcoming departures
railyard run -v railyard.json build      # run one line now, in the terminal
railyard serve railyard.json             # run the schedule and the panel
```

The demo stations only pretend to work: nothing is executed.

## A small network

```json
{
  "name": "home lab",
  "timezone": "Europe/Istanbul",
  "defaults": {"timeout": "10m", "retries": 1},
  "lines": [
    {"id": "build", "name": "Build", "schedule": "0 2 * * *", "stations": [
      {"id": "fetch", "run": ["git", "pull", "--ff-only"], "dir": "/srv/app"},
      {"id": "test", "run": ["go", "test", "./..."], "dir": "/srv/app", "after": ["fetch"], "retries": 2},
      {"id": "vet", "run": ["go", "vet", "./..."], "dir": "/srv/app", "after": ["fetch"]},
      {"id": "dist", "run": ["make dist"], "shell": true, "dir": "/srv/app", "after": ["test", "vet"]}
    ]},
    {"id": "deploy", "name": "Deploy", "follows": ["build"], "overlap": "queue", "stations": [
      {"id": "ship", "run": ["/srv/app/deploy.sh"], "timeout": "2m", "retries": 0}
    ]},
    {"id": "backup", "name": "Backups", "schedule": "*/30 * * * *", "stations": [
      {"id": "dump", "run": ["pg_dump", "-Fc", "-f", "/backups/app.dump", "app"]},
      {"id": "upload", "run": ["rclone", "copy", "/backups", "remote:backups"], "after": ["dump"], "retries": 3}
    ]}
  ]
}
```

```
$ railyard check railyard.json
ok: railyard.json: 3 lines, 7 stations, timezone Europe/Istanbul, 4 stations at a time

LINE    DEPARTS       ROUTE
build   0 2 * * *     fetch -> {test, vet} -> dist
deploy  after build   ship
backup  */30 * * * *  dump -> upload
```

Every key is described in [docs/configuration.md](docs/configuration.md).

## The panel

| Page | What it shows |
|---|---|
| Network map | Every line on one map: stations by dependency, interchanges where a line departs on another's arrival, trains in service and stations that failed last time |
| Departures | A dot-matrix board of the next departures, the trips in service and everything that arrived, failed or did not run |
| Service status | Each line's level (good service, minor or severe delays, suspended) from its last 20 trips, with a strip of those trips |
| Train graph | Time across, stations down: each trip a line through the stations it visited, so slow stations and failures stand out |
| Line | The line diagram, station timings, the timetable, recent trips, and dispatch, suspend and resume |
| Trip | The journey station by station, every attempt, and the command's output, live while it runs |

| | |
|---|---|
| ![Departures](docs/screenshots/departures.png) | ![Service status](docs/screenshots/service-status.png) |
| ![Line](docs/screenshots/line.png) | ![Trip](docs/screenshots/trip.png) |

![Train graph](docs/screenshots/train-graph.png)

## Command line

```
railyard serve [flags] [config]
  -addr 127.0.0.1:8746      panel address
  -data railyard-data       directory for trips.jsonl (empty: memory only)
  -keep 500                 trips kept per line
  -token / $RAILYARD_TOKEN  require a token for the API
  -listen-any               allow a non-loopback address (needs a token)
  -read-only                the panel watches but cannot dispatch, cancel or suspend
  -demo                     run the invented network instead

railyard check [config]           validate and print the lines
railyard next [-n 10] [config]    upcoming departures
railyard run [-follow] [-v] [config] line
                                  run a line once; exit 1 if it does not arrive cleanly
```

`config` defaults to `railyard.json` in the current directory.

## Running it in a container

```sh
docker compose -f deploy/docker-compose.yml up --build
```

The image runs the demo, published on the host's loopback only. For real
lines, run the binary where the commands live: the image deliberately
contains nothing for them to run.

## Security

railyard runs the commands in its configuration with the rights of the user
that starts it, so treat that file like a crontab. The panel listens on
loopback, needs a token for anything else, refuses cross-site requests and
can be made read-only; it can only start lines that are already configured.
See [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
