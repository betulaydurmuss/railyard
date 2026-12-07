package sched

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/runner"
)

// fake fails a station for its first fails[station] attempts and holds
// stations listed in hold until released.
type fake struct {
	mu    sync.Mutex
	fails map[string]int
	calls map[string]int
	order []string
	hold  map[string]chan struct{}
}

func (f *fake) Run(ctx context.Context, j runner.Job, out io.Writer) runner.Result {
	f.mu.Lock()
	f.calls[j.Station]++
	n := f.calls[j.Station]
	f.order = append(f.order, j.Station)
	h := f.hold[j.Station]
	f.mu.Unlock()
	fmt.Fprintf(out, "%s attempt %d\n", j.Station, j.Attempt)
	if h != nil {
		select {
		case <-h:
		case <-ctx.Done():
			return runner.Result{Exit: -1, Err: ctx.Err()}
		}
	}
	if n <= f.fails[j.Station] {
		return runner.Result{Exit: 1}
	}
	return runner.Result{}
}

func network(t *testing.T, src string) *config.Network {
	t.Helper()
	n, err := config.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func start(t *testing.T, n *config.Network, f *fake) (*Scheduler, <-chan Event) {
	t.Helper()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	h, _ := history.Open("", 0)
	s := New(Options{Network: n, Runner: f, History: h})
	ev, unsub := s.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; unsub() })
	for s.Departures(1) == nil && n.Lines[0].Sched() != nil {
		time.Sleep(time.Millisecond)
	}
	waitRunning(t, s)
	return s, ev
}

func waitRunning(t *testing.T, s *Scheduler) {
	t.Helper()
	for range 1000 {
		s.mu.Lock()
		ok := s.ctx != nil
		s.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("scheduler did not start")
}

// arrival waits for a finished trip of the given line.
func arrival(t *testing.T, ev <-chan Event, line string) *history.Trip {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-ev:
			if e.Kind == "trip" && e.Trip.Line == line && history.Done(e.Trip.Status) {
				return e.Trip
			}
		case <-timeout:
			t.Fatalf("no arrival on %s", line)
		}
	}
}

const diamond = `{"defaults": {"backoff": "1ms"}, "lines": [
  {"id": "build", "stations": [
    {"id": "fetch", "run": ["x"]},
    {"id": "test", "run": ["x"], "after": ["fetch"], "retries": 2},
    {"id": "lint", "run": ["x"], "after": ["fetch"]},
    {"id": "pack", "run": ["x"], "after": ["test", "lint"]},
    {"id": "docs", "run": ["x"], "after": ["fetch"], "allow_failure": true},
    {"id": "site", "run": ["x"], "after": ["docs"]}
  ]},
  {"id": "deploy", "follows": ["build"], "stations": [{"id": "ship", "run": ["x"]}]}
]}`

func TestTripRetriesAndFollows(t *testing.T) {
	f := &fake{fails: map[string]int{"test": 2, "docs": 1}}
	s, ev := start(t, network(t, diamond), f)
	tr, err := s.Dispatch("build")
	if err != nil || tr == nil || tr.ID != "build-1" || tr.Trigger != ByHand {
		t.Fatalf("%+v %v", tr, err)
	}
	got := arrival(t, ev, "build")
	if got.Status != history.OK {
		t.Fatalf("status %s", got.Status)
	}
	if n := len(got.Stop("test").Attempts); n != 3 {
		t.Fatalf("test ran %d times", n)
	}
	if got.Stop("docs").Status != history.Failed || got.Stop("site").Status != history.OK {
		t.Fatalf("docs %s site %s", got.Stop("docs").Status, got.Stop("site").Status)
	}
	if out := got.Stop("test").Attempts[2].Output; out != "test attempt 3\n" {
		t.Fatalf("output %q", out)
	}
	dep := arrival(t, ev, "deploy")
	if dep.Trigger != ByFollow+"build" || dep.Status != history.OK {
		t.Fatalf("deploy %+v", dep)
	}
	f.mu.Lock()
	order := strings.Join(f.order, ",")
	f.mu.Unlock()
	if !strings.HasPrefix(order, "fetch,") || !strings.Contains(order, "pack") || strings.Index(order, "pack") < strings.LastIndex(order, "test") {
		t.Fatalf("order %s", order)
	}
}

func TestFailureSkipsDependents(t *testing.T) {
	f := &fake{fails: map[string]int{"test": 9}}
	s, ev := start(t, network(t, diamond), f)
	s.Dispatch("build")
	got := arrival(t, ev, "build")
	if got.Status != history.Failed || got.Stop("pack").Status != history.Skipped || got.Stop("lint").Status != history.OK {
		t.Fatalf("status %s pack %s lint %s", got.Status, got.Stop("pack").Status, got.Stop("lint").Status)
	}
	time.Sleep(50 * time.Millisecond)
	if len(s.hist.Line("deploy", 0)) != 0 {
		t.Fatal("deploy should not follow a failed build")
	}
}

const single = `{"lines": [{"id": "a", "overlap": "%s", "stations": [{"id": "s", "run": ["x"]}]}]}`

func TestOverlapSkip(t *testing.T) {
	f := &fake{hold: map[string]chan struct{}{"s": make(chan struct{})}}
	s, ev := start(t, network(t, fmt.Sprintf(single, "skip")), f)
	s.Dispatch("a")
	second, _ := s.Dispatch("a")
	if second == nil || second.Status != history.Skipped || second.Note == "" {
		t.Fatalf("%+v", second)
	}
	if s.InService("a") == nil || len(s.Active()) != 1 {
		t.Fatal("first trip should be in service")
	}
	close(f.hold["s"])
	if got := arrival(t, ev, "a"); got.ID != "a-2" {
		// the skipped trip arrives first
		t.Fatalf("first arrival %s", got.ID)
	}
	if got := arrival(t, ev, "a"); got.ID != "a-1" || got.Status != history.OK {
		t.Fatalf("%+v", got)
	}
}

func TestOverlapQueue(t *testing.T) {
	f := &fake{hold: map[string]chan struct{}{"s": make(chan struct{})}}
	s, ev := start(t, network(t, fmt.Sprintf(single, "queue")), f)
	s.Dispatch("a")
	if q, err := s.Dispatch("a"); q != nil || err != nil {
		t.Fatalf("want queued, got %+v %v", q, err)
	}
	if s.Queued("a") != 1 || !s.Departures(5)[0].Queued {
		t.Fatal("departure not queued")
	}
	close(f.hold["s"])
	arrival(t, ev, "a")
	if got := arrival(t, ev, "a"); got.ID != "a-2" || got.Status != history.OK {
		t.Fatalf("%+v", got)
	}
}

func TestCancel(t *testing.T) {
	f := &fake{hold: map[string]chan struct{}{"s": make(chan struct{})}}
	s, ev := start(t, network(t, fmt.Sprintf(single, "skip")), f)
	tr, _ := s.Dispatch("a")
	for {
		if out, _ := s.Output(tr.ID, "s"); out != "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Cancel(tr.ID); err != nil {
		t.Fatal(err)
	}
	got := arrival(t, ev, "a")
	if got.Status != history.Cancelled || got.Note != "cancelled by hand" {
		t.Fatalf("%+v", got)
	}
	if err := s.Cancel(tr.ID); !errors.Is(err, ErrNoTrip) {
		t.Fatalf("second cancel: %v", err)
	}
	if out, ok := s.Output(tr.ID, "s"); !ok || out != "s attempt 1\n" {
		t.Fatalf("stored output %q", out)
	}
	if s.Trip(tr.ID) == nil {
		t.Fatal("trip not in history")
	}
}

func TestSchedule(t *testing.T) {
	n := network(t, `{"lines": [
		{"id": "tick", "schedule": "@every 1s", "stations": [{"id": "s", "run": ["x"]}]},
		{"id": "slow", "schedule": "0 0 1 1 *", "paused": true, "stations": [{"id": "s", "run": ["x"]}]}
	]}`)
	s, ev := start(t, n, &fake{})
	got := arrival(t, ev, "tick")
	if got.Trigger != BySchedule || got.Due.Nanosecond() != 0 || got.Delay() > time.Second {
		t.Fatalf("%+v", got)
	}
	deps := s.Departures(4)
	if len(deps) != 4 || deps[0].Line != "tick" {
		t.Fatalf("%+v", deps)
	}
	if !s.Paused("slow") || s.Next("slow").IsZero() {
		t.Fatal("slow should be paused with a next time")
	}
	if err := s.Pause("slow", false); err != nil || s.Paused("slow") {
		t.Fatal("resume")
	}
	if err := s.Pause("nope", true); !errors.Is(err, ErrNoLine) {
		t.Fatal(err)
	}
}

func TestDispatchErrors(t *testing.T) {
	n := network(t, fmt.Sprintf(single, "skip"))
	h, _ := history.Open("", 0)
	s := New(Options{Network: n, Runner: &fake{}, History: h})
	if _, err := s.Dispatch("a"); !errors.Is(err, ErrNotRunning) {
		t.Fatal(err)
	}
	s2, _ := start(t, n, &fake{})
	if _, err := s2.Dispatch("zzz"); !errors.Is(err, ErrNoLine) {
		t.Fatal(err)
	}
}
