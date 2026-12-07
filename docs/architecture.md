# Architecture

```
cmd/railyard          check, next, run, serve
internal/cron         schedule expressions and their next activation
internal/config       loading, validation, station order and map tracks
internal/runner       running one command: timeout, process group, output tail
internal/sched        departures, trips, retries, follows, events
internal/history      finished trips in memory and in trips.jsonl; statistics
internal/demo         an invented network, a pretend runner and a seeded past
internal/server       JSON API, server-sent events, the embedded panel
```

## A trip

1. **Departure.** The scheduler keeps the next due time of every scheduled
   line and sleeps until the earliest. A departure can also come from the
   panel (`manual`) or from another line arriving (`follow:<line>`).
2. **Overlap.** If the line already has a trip in service, the new
   departure is either recorded as a trip that did not run (`skip`) or put
   in a short queue that leaves when the current trip arrives (`queue`).
3. **Stations.** A trip goroutine walks the stations in dependency order
   and starts each one as soon as everything it waits for has passed. A
   shared semaphore of `max_parallel` slots bounds the work across all
   lines; a station gives its slot back while it waits to retry.
4. **Attempts.** Each attempt writes into a 64 KiB tail buffer the panel can
   read while it runs. A failed attempt is retried after the backoff, which
   doubles each time.
5. **Arrival.** The trip is `ok` unless a station without `allow_failure`
   failed. It is appended to `trips.jsonl`, and followers depart if it
   arrived cleanly.

Every change to a trip is published to subscribers as a deep copy, so the
event stream and the API never share memory with a running trip. A slow
subscriber misses events instead of slowing trips down; the panel reloads
the affected page on the next event anyway.

## History

`trips.jsonl` holds one finished trip per line of JSON. On start-up it is
read, cut to the newest `-keep` trips per line, and rewritten through a
temporary file and a rename; a half-written last line from a crash is
skipped. Trip numbers continue from the highest number found.

## Service levels

The status board reads the newest 20 trips of each line:

| Level | When |
|---|---|
| Good service | Everything arrived, retries on fewer than a quarter of trips |
| Minor delays | A failure, a skipped or cancelled departure, or frequent retries |
| Severe delays | The last two finished trips failed, or fewer than half of four or more arrived |
| Suspended | The line is paused |

## The panel

The panel is static HTML, CSS and JavaScript embedded in the binary. It
loads JSON from the API and keeps an `EventSource` open on `/api/stream`;
trip events update the ticker and reload the page currently shown. The
drawings are SVG strings built in `map.js`:

- the **network map** places each line on its own row, followers beneath the
  line they follow and starting where it ends, with stations positioned by
  depth (longest chain of waits) and lane (position among stations at the
  same depth), and 45-degree track between lanes;
- the **train graph** is a time-distance diagram: time across, stations
  down, and each trip a line through the stations it visited.
