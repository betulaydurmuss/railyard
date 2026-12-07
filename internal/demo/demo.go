// Package demo provides an invented network, a runner that pretends to
// execute its stations, and a few days of past trips, so the panel can be
// shown without running anything real.
package demo

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/runner"
)

// Network is the demo configuration. The commands look real but only the
// demo runner ever sees them; nothing is executed.
const Network = `{
  "name": "Northgate Yard",
  "max_parallel": 6,
  "defaults": {"timeout": "5m", "retries": 1, "backoff": "2s"},
  "lines": [
    {"id": "ingest", "name": "Ingest", "color": "#e1251b", "schedule": "@every 2m", "stations": [
      {"id": "pull-feeds", "name": "Pull feeds", "run": ["./bin/feeds", "pull", "--all"]},
      {"id": "validate", "name": "Validate", "run": ["./bin/feeds", "validate"], "after": ["pull-feeds"]},
      {"id": "dedupe", "name": "Dedupe", "run": ["./bin/feeds", "dedupe"], "after": ["validate"]},
      {"id": "enrich", "name": "Enrich", "run": ["./bin/enrich", "--geo", "--fx"], "after": ["validate"], "retries": 2},
      {"id": "load", "name": "Load warehouse", "run": ["psql", "-f", "sql/load_orders.sql"], "after": ["dedupe", "enrich"]}
    ]},
    {"id": "build", "name": "Build", "color": "#0098d4", "schedule": "@every 3m", "stations": [
      {"id": "checkout", "name": "Checkout", "run": ["git", "pull", "--ff-only"]},
      {"id": "unit", "name": "Unit tests", "run": ["go", "test", "./..."], "after": ["checkout"]},
      {"id": "lint", "name": "Lint", "run": ["golangci-lint", "run"], "after": ["checkout"]},
      {"id": "vet", "name": "Vet", "run": ["go", "vet", "./..."], "after": ["checkout"]},
      {"id": "compile", "name": "Compile", "run": ["go", "build", "-o", "dist/", "./cmd/..."], "after": ["unit", "lint", "vet"]},
      {"id": "package", "name": "Package", "run": ["docker", "build", "-t", "northgate:latest", "."], "after": ["compile"]}
    ]},
    {"id": "deploy", "name": "Deploy", "color": "#00a650", "follows": ["build"], "overlap": "queue", "stations": [
      {"id": "plan", "name": "Plan", "run": ["./deploy/plan.sh"]},
      {"id": "migrate", "name": "Migrate", "run": ["./bin/migrate", "up"], "after": ["plan"], "retries": 0},
      {"id": "canary", "name": "Canary", "run": ["./deploy/canary.sh", "5%"], "after": ["migrate"]},
      {"id": "promote", "name": "Promote", "run": ["./deploy/promote.sh"], "after": ["canary"]}
    ]},
    {"id": "reports", "name": "Reports", "color": "#f7a800", "follows": ["ingest"], "stations": [
      {"id": "aggregate", "name": "Aggregate", "run": ["./bin/reports", "aggregate"]},
      {"id": "render", "name": "Render PDFs", "run": ["./bin/reports", "render", "--pdf"], "after": ["aggregate"]},
      {"id": "mail", "name": "Mail out", "run": ["./bin/reports", "mail"], "after": ["render"], "allow_failure": true}
    ]},
    {"id": "search", "name": "Search index", "color": "#f49ac1", "follows": ["ingest"], "stations": [
      {"id": "export", "name": "Export", "run": ["./bin/search", "export"]},
      {"id": "reindex", "name": "Reindex", "run": ["./bin/search", "reindex"], "after": ["export"]},
      {"id": "swap", "name": "Swap alias", "run": ["./bin/search", "swap-alias"], "after": ["reindex"]}
    ]},
    {"id": "backup", "name": "Backups", "color": "#9b4f96", "schedule": "*/5 * * * *", "stations": [
      {"id": "snapshot", "name": "Snapshot", "run": ["pg_dump", "-Fc", "-f", "/backups/main.dump", "northgate"]},
      {"id": "compress", "name": "Compress", "run": ["zstd", "-19", "/backups/main.dump"], "after": ["snapshot"]},
      {"id": "upload", "name": "Upload", "run": ["aws", "s3", "cp", "/backups/main.dump.zst", "s3://northgate-backups/"], "after": ["compress"], "retries": 3},
      {"id": "verify", "name": "Verify", "run": ["./bin/restore-test"], "after": ["upload"]}
    ]},
    {"id": "certs", "name": "Certificates", "color": "#ef7b10", "schedule": "@every 7m", "stations": [
      {"id": "scan", "name": "Scan", "run": ["./bin/certs", "scan"]},
      {"id": "renew", "name": "Renew", "run": ["./bin/certs", "renew"], "after": ["scan"]}
    ]},
    {"id": "cleanup", "name": "Cleanup", "color": "#894e24", "schedule": "0 3 * * *", "paused": true, "stations": [
      {"id": "prune-logs", "name": "Prune logs", "run": ["find", "/var/log/northgate", "-mtime", "+14", "-delete"]},
      {"id": "vacuum", "name": "Vacuum", "run": ["psql", "-c", "VACUUM ANALYZE"]},
      {"id": "rotate", "name": "Rotate keys", "run": ["./bin/keys", "rotate"], "after": ["prune-logs", "vacuum"]}
    ]}
  ]
}`

// Load parses the demo network.
func Load() *config.Network {
	n, err := config.Parse([]byte(Network))
	if err != nil {
		panic(err)
	}
	return n
}

// profile is how a station behaves: typical duration and failure odds.
type profile struct {
	mean time.Duration
	fail float64
	log  []string
}

var profiles = map[string]profile{
	"pull-feeds": {6 * time.Second, 0.03, []string{"GET feeds/orders.ndjson 200", "GET feeds/stock.ndjson 200", "GET feeds/returns.ndjson 200"}},
	"validate":   {4 * time.Second, 0.02, []string{"schema orders v7 ok", "rejected %d rows with empty sku"}},
	"dedupe":     {5 * time.Second, 0.01, []string{"%d duplicates dropped"}},
	"enrich":     {8 * time.Second, 0.12, []string{"geo lookup cache hit 94%%", "currency rates as of 06:00"}},
	"load":       {7 * time.Second, 0.03, []string{"COPY staging.orders %d rows", "swap partition p_today"}},
	"checkout":   {2 * time.Second, 0.01, []string{"fetched origin main", "HEAD is now at %x"}},
	"unit":       {14 * time.Second, 0.08, []string{"ok  inventory  %d.%ds", "ok  billing    1.204s", "ok  api        3.88s"}},
	"lint":       {6 * time.Second, 0.04, []string{"0 issues"}},
	"vet":        {4 * time.Second, 0.01, []string{"vet: clean"}},
	"compile":    {9 * time.Second, 0.02, []string{"linking northgate-api", "binary %d KB"}},
	"package":    {5 * time.Second, 0.02, []string{"image sha256:%x", "pushed registry.internal/northgate:%d"}},
	"plan":       {3 * time.Second, 0.02, []string{"%d changes, 0 to destroy"}},
	"migrate":    {6 * time.Second, 0.06, []string{"applying 20261207_%d_add_index", "migration complete"}},
	"canary":     {12 * time.Second, 0.07, []string{"5%% traffic for 10m", "p99 %dms within budget"}},
	"promote":    {4 * time.Second, 0.01, []string{"100%% traffic on new version"}},
	"aggregate":  {9 * time.Second, 0.03, []string{"rolled up %d orders"}},
	"render":     {11 * time.Second, 0.04, []string{"rendered %d pages"}},
	"mail":       {3 * time.Second, 0.15, []string{"queued %d messages", "smtp relay accepted"}},
	"export":     {7 * time.Second, 0.02, []string{"exported %d documents"}},
	"reindex":    {16 * time.Second, 0.05, []string{"bulk index %d/s"}},
	"swap":       {2 * time.Second, 0.01, []string{"alias products -> products_%d"}},
	"snapshot":   {8 * time.Second, 0.02, []string{"snapshot pg-main-%d"}},
	"compress":   {10 * time.Second, 0.01, []string{"zstd ratio 4.%d"}},
	"upload":     {9 * time.Second, 0.18, []string{"PUT s3://northgate-backups/%x", "uploaded %d MB"}},
	"verify":     {6 * time.Second, 0.03, []string{"restore test ok, %d tables"}},
	"scan":       {3 * time.Second, 0.01, []string{"%d certificates, earliest expiry in 41 days"}},
	"renew":      {4 * time.Second, 0.05, []string{"nothing to renew"}},
	"prune-logs": {5 * time.Second, 0.01, []string{"removed %d files"}},
	"vacuum":     {12 * time.Second, 0.02, []string{"vacuum analyze done"}},
	"rotate":     {3 * time.Second, 0.02, []string{"rotated %d keys"}},
}

var failures = []string{
	"connection reset by peer",
	"context deadline exceeded while waiting for lock",
	"exit status 1",
	"503 Service Unavailable",
	"assertion failed: expected 200 rows, got 199",
	"disk quota exceeded",
}

// Runner pretends to run demo stations. Speed divides every duration, so
// 2 makes trips twice as quick.
type Runner struct {
	Speed float64

	mu  sync.Mutex
	rng *rand.Rand
}

// NewRunner returns a runner with its own random source.
func NewRunner(seed uint64, speed float64) *Runner {
	if speed <= 0 {
		speed = 1
	}
	return &Runner{Speed: speed, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))} //nolint:gosec // invented data
}

func (r *Runner) roll() (float64, float64, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rng.Float64(), r.rng.NormFloat64(), r.rng.IntN(9000) + 100
}

// Run writes plausible output over a plausible time and sometimes fails.
func (r *Runner) Run(ctx context.Context, j runner.Job, out io.Writer) runner.Result {
	p := lookup(j.Station)
	u, z, n := r.roll()
	d := duration(p.mean, z) / time.Duration(r.Speed*100) * 100
	fail := u < p.fail
	steps := len(p.log) + 1
	fmt.Fprintf(out, "$ %s  # %s, attempt %d\n", strings.Join(j.Run, " "), j.Station, j.Attempt)
	for i, l := range p.log {
		select {
		case <-ctx.Done():
			fmt.Fprintln(out, "signal: terminated")
			return runner.Result{Exit: -1, Err: ctx.Err()}
		case <-time.After(d / time.Duration(steps)):
		}
		fmt.Fprintln(out, fill(l, n+i))
	}
	select {
	case <-ctx.Done():
		fmt.Fprintln(out, "signal: terminated")
		return runner.Result{Exit: -1, Err: ctx.Err()}
	case <-time.After(d / time.Duration(steps)):
	}
	if fail {
		fmt.Fprintln(out, "error:", failures[n%len(failures)])
		return runner.Result{Exit: 1 + n%3}
	}
	fmt.Fprintln(out, "done")
	return runner.Result{}
}

func lookup(station string) profile {
	if p, ok := profiles[station]; ok {
		return p
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(station))
	return profile{mean: time.Duration(2+h.Sum32()%10) * time.Second, fail: 0.03, log: []string{"working"}}
}

func duration(mean time.Duration, z float64) time.Duration {
	f := math.Exp(0.35 * z)
	return max(time.Duration(float64(mean)*f), 300*time.Millisecond)
}

func fill(format string, n int) string {
	if !strings.Contains(format, "%") {
		return format
	}
	return fmt.Sprintf(format, n, n%10)
}

// Seed fills h with past trips for every scheduled or following line,
// as if the network had been running for span before now.
func Seed(h *history.Store, n *config.Network, now time.Time, span time.Duration, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, seed+1)) //nolint:gosec // invented data
	type due struct {
		line    *config.Line
		at      time.Time
		trigger string
	}
	var queue []due
	start := now.Add(-span)
	for _, l := range n.Lines {
		if l.Sched() == nil || l.Paused {
			continue
		}
		// Thin out frequent lines so a few days do not become thousands
		// of trips; the seeded past only has to look lived in.
		step := time.Duration(0)
		for t := l.Sched().Next(start); t.Before(now.Add(-time.Minute)); t = l.Sched().Next(t.Add(step)) {
			queue = append(queue, due{l, t, "schedule"})
			if step == 0 {
				step = max(l.Sched().Next(t).Sub(t)*4, 0) // every fifth departure
			}
		}
	}
	for len(queue) > 0 {
		best := 0
		for i := range queue {
			if queue[i].at.Before(queue[best].at) {
				best = i
			}
		}
		d := queue[best]
		queue = append(queue[:best], queue[best+1:]...)
		t := simulate(d.line, d.at, d.trigger, h.NextNumber(d.line.ID), rng)
		if !t.Finished.Before(now) {
			continue
		}
		_ = h.Add(t)
		if t.Status == history.OK {
			for _, f := range n.Followers(d.line.ID) {
				if !f.Paused {
					queue = append(queue, due{f, t.Finished, "follow:" + d.line.ID})
				}
			}
		}
	}
}

// simulate produces a finished trip the way the scheduler would.
func simulate(l *config.Line, at time.Time, trigger string, num int, rng *rand.Rand) *history.Trip {
	t := &history.Trip{ID: fmt.Sprintf("%s-%d", l.ID, num), Line: l.ID, Number: num, Trigger: trigger, Due: at, Status: history.OK}
	delay := time.Duration(rng.IntN(1500)) * time.Millisecond
	t.Started = at.Add(delay)
	ends := map[string]time.Time{}
	status := map[string]string{}
	for _, st := range l.Order() {
		stop := &history.Stop{Station: st.ID, AllowFailure: st.AllowFailure}
		t.Stops = append(t.Stops, stop)
		begin := t.Started
		blocked := false
		for _, a := range st.After {
			if ends[a].After(begin) {
				begin = ends[a]
			}
			if s := status[a]; s == history.Skipped || s == history.Failed && !l.Station(a).AllowFailure {
				blocked = true
			}
		}
		if blocked {
			stop.Status = history.Skipped
			status[st.ID] = history.Skipped
			ends[st.ID] = begin
			continue
		}
		p := lookup(st.ID)
		stop.Started = begin
		cur := begin
		for a := 1; ; a++ {
			d := duration(p.mean, rng.NormFloat64())
			att := &history.Attempt{N: a, Started: cur, Finished: cur.Add(d)}
			stop.Attempts = append(stop.Attempts, att)
			cur = att.Finished
			if rng.Float64() >= p.fail {
				att.Output = "done\n"
				stop.Status = history.OK
				break
			}
			att.Exit = 1
			att.Output = "error: " + failures[rng.IntN(len(failures))] + "\n"
			if a > *st.Retries {
				stop.Status = history.Failed
				break
			}
			cur = cur.Add(time.Duration(st.Backoff) << (a - 1))
		}
		stop.Finished = cur
		ends[st.ID] = cur
		status[st.ID] = stop.Status
		if stop.Status == history.Failed && !st.AllowFailure {
			t.Status = history.Failed
		}
	}
	t.Finished = t.Started
	for _, e := range ends {
		if e.After(t.Finished) {
			t.Finished = e
		}
	}
	return t
}
