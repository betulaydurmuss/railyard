// Package sched departs lines on their schedules, drives each trip through
// its stations in dependency order and reports every change to subscribers.
package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/runner"
)

// Triggers recorded on a trip.
const (
	BySchedule = "schedule"
	ByHand     = "manual"
	// ByFollow is a prefix: "follow:<line>".
	ByFollow = "follow:"
)

// MaxQueue bounds how many departures wait behind a running trip on a
// line whose overlap policy is "queue".
const MaxQueue = 5

// MaxBackoff caps the wait between attempts.
const MaxBackoff = 5 * time.Minute

// Errors returned to callers.
var (
	ErrNotRunning = errors.New("scheduler is not running")
	ErrNoLine     = errors.New("no such line")
	ErrNoTrip     = errors.New("no such trip in service")
)

// Event is one change. Kind is "trip" when a trip changed and "line" when
// a line was paused, resumed or had a departure queued.
type Event struct {
	Kind string        `json:"kind"`
	Trip *history.Trip `json:"trip,omitempty"`
	Line string        `json:"line,omitempty"`
}

// Options configure New.
type Options struct {
	Network *config.Network
	Runner  runner.Runner
	History *history.Store
	Log     *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Scheduler owns every trip in service.
type Scheduler struct {
	net  *config.Network
	run  runner.Runner
	hist *history.Store
	log  *slog.Logger
	now  func() time.Time
	sem  chan struct{}

	mu     sync.Mutex
	ctx    context.Context
	active map[string]*service
	queued map[string][]departure
	paused map[string]bool
	next   map[string]time.Time
	subs   map[chan Event]struct{}
	wg     sync.WaitGroup
}

type service struct {
	trip   *history.Trip
	cancel context.CancelFunc
	tails  map[string]*runner.Tail
	byHand bool
}

type departure struct {
	trigger string
	due     time.Time
}

// New builds a scheduler. Lines marked paused in the configuration start
// suspended.
func New(opt Options) *Scheduler {
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	log := opt.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Scheduler{
		net: opt.Network, run: opt.Runner, hist: opt.History, log: log, now: now,
		sem:    make(chan struct{}, opt.Network.MaxParallel),
		active: map[string]*service{}, queued: map[string][]departure{},
		paused: map[string]bool{}, next: map[string]time.Time{},
		subs: map[chan Event]struct{}{},
	}
	for _, l := range opt.Network.Lines {
		if l.Paused {
			s.paused[l.ID] = true
		}
	}
	return s
}

// Network is the configuration being run.
func (s *Scheduler) Network() *config.Network { return s.net }

// Run departs lines until ctx ends, then cancels every trip in service and
// waits for them to stop. Departures missed while the process was not
// running are not made up.
func (s *Scheduler) Run(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	now := s.now()
	for _, l := range s.net.Lines {
		if l.Sched() != nil {
			s.next[l.ID] = l.Sched().Next(now)
		}
	}
	s.mu.Unlock()

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		wait := s.tick()
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			s.wg.Wait()
			return
		case <-timer.C:
		}
	}
}

// tick departs every line that is due and returns how long to sleep.
func (s *Scheduler) tick() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	wait := time.Hour
	for _, l := range s.net.Lines {
		due, ok := s.next[l.ID]
		if !ok {
			continue
		}
		if !due.After(now) {
			s.next[l.ID] = l.Sched().Next(now)
			if s.paused[l.ID] {
				s.log.Info("departure passed: line suspended", "line", l.ID, "due", due)
			} else {
				s.departLocked(l, BySchedule, due)
			}
			due = s.next[l.ID]
		}
		if d := due.Sub(now); d < wait {
			wait = d
		}
	}
	return max(wait, 10*time.Millisecond)
}

// Dispatch departs a line now, by hand. It returns the trip, which may be
// a skipped one, or nil when the departure was queued.
func (s *Scheduler) Dispatch(line string) (*history.Trip, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx == nil {
		return nil, ErrNotRunning
	}
	l := s.net.Line(line)
	if l == nil {
		return nil, ErrNoLine
	}
	t := s.departLocked(l, ByHand, s.now())
	if t == nil {
		return nil, nil
	}
	return t.Clone(), nil
}

// Cancel stops a trip in service.
func (s *Scheduler) Cancel(tripID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sv := range s.active {
		if sv.trip.ID == tripID {
			sv.byHand = true
			sv.cancel()
			return nil
		}
	}
	return ErrNoTrip
}

// Pause suspends or resumes a line's scheduled and following departures.
// Dispatching by hand still works.
func (s *Scheduler) Pause(line string, paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.net.Line(line) == nil {
		return ErrNoLine
	}
	if paused {
		s.paused[line] = true
	} else {
		delete(s.paused, line)
	}
	s.publishLocked(Event{Kind: "line", Line: line})
	return nil
}

// Paused reports whether a line is suspended.
func (s *Scheduler) Paused(line string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused[line]
}

// departLocked starts a trip, queues it or records it as skipped.
func (s *Scheduler) departLocked(l *config.Line, trigger string, due time.Time) *history.Trip {
	if s.active[l.ID] != nil {
		if l.Overlap == "queue" && len(s.queued[l.ID]) < MaxQueue {
			s.queued[l.ID] = append(s.queued[l.ID], departure{trigger, due})
			s.publishLocked(Event{Kind: "line", Line: l.ID})
			return nil
		}
		t := s.newTrip(l, trigger, due)
		t.Status, t.Note = history.Skipped, "previous trip still in service"
		for _, st := range t.Stops {
			st.Status = history.Skipped
		}
		s.record(t)
		s.publishLocked(Event{Kind: "trip", Trip: t.Clone()})
		return t
	}
	t := s.newTrip(l, trigger, due)
	t.Status, t.Started = history.Running, s.now()
	ctx, cancel := context.WithCancel(s.ctx)
	sv := &service{trip: t, cancel: cancel, tails: map[string]*runner.Tail{}}
	s.active[l.ID] = sv
	s.publishLocked(Event{Kind: "trip", Trip: t.Clone()})
	s.log.Info("departed", "trip", t.ID, "trigger", trigger)
	s.wg.Add(1)
	go s.drive(ctx, l, sv)
	return t
}

func (s *Scheduler) newTrip(l *config.Line, trigger string, due time.Time) *history.Trip {
	n := s.hist.NextNumber(l.ID)
	t := &history.Trip{ID: fmt.Sprintf("%s-%d", l.ID, n), Line: l.ID, Number: n, Trigger: trigger, Due: due, Status: history.Waiting}
	for _, st := range l.Order() {
		t.Stops = append(t.Stops, &history.Stop{Station: st.ID, Status: history.Waiting, AllowFailure: st.AllowFailure})
	}
	return t
}

func (s *Scheduler) record(t *history.Trip) {
	if err := s.hist.Add(t); err != nil {
		s.log.Error("history not saved", "trip", t.ID, "err", err)
	}
}

// drive runs a trip's stations, each as soon as everything it waits for
// has passed. A failed station skips the stations after it; independent
// branches carry on.
func (s *Scheduler) drive(ctx context.Context, l *config.Line, sv *service) {
	defer s.wg.Done()
	type done struct {
		id     string
		status string
	}
	results := make(chan done)
	status := map[string]string{}
	running := 0
	for {
		for _, st := range l.Order() {
			if status[st.ID] != "" {
				continue
			}
			ready, blocked := true, ""
			for _, a := range st.After {
				switch status[a] {
				case history.OK:
				case history.Failed:
					if !l.Station(a).AllowFailure {
						blocked = a
					}
				case history.Skipped, history.Cancelled:
					blocked = a
				default:
					ready = false
				}
			}
			switch {
			case blocked != "":
				status[st.ID] = history.Skipped
				s.setStop(sv, st.ID, history.Skipped)
			case ready && ctx.Err() != nil:
				status[st.ID] = history.Cancelled
				s.setStop(sv, st.ID, history.Cancelled)
			case ready:
				status[st.ID] = history.Running
				running++
				go func(st *config.Station) {
					results <- done{st.ID, s.station(ctx, l, sv, st)}
				}(st)
			}
		}
		if running == 0 {
			break
		}
		r := <-results
		running--
		status[r.id] = r.status
	}
	s.finish(ctx, l, sv)
}

func (s *Scheduler) setStop(sv *service, station, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop := sv.trip.Stop(station)
	stop.Status = status
	s.publishLocked(Event{Kind: "trip", Trip: sv.trip.Clone()})
}

// station runs one station with its retries and returns its final state.
func (s *Scheduler) station(ctx context.Context, l *config.Line, sv *service, st *config.Station) string {
	for attempt := 1; ; attempt++ {
		select {
		case s.sem <- struct{}{}:
		case <-ctx.Done():
			s.setStop(sv, st.ID, history.Cancelled)
			return history.Cancelled
		}
		tail := &runner.Tail{}
		s.mu.Lock()
		stop := sv.trip.Stop(st.ID)
		now := s.now()
		if stop.Started.IsZero() {
			stop.Started = now
		}
		stop.Status = history.Running
		att := &history.Attempt{N: attempt, Started: now}
		stop.Attempts = append(stop.Attempts, att)
		sv.tails[st.ID] = tail
		s.publishLocked(Event{Kind: "trip", Trip: sv.trip.Clone()})
		s.mu.Unlock()

		res := s.run.Run(ctx, runner.Job{
			Trip: sv.trip.ID, Line: l.ID, Station: st.ID, Attempt: attempt,
			Run: st.Run, Shell: st.Shell, Dir: st.Dir, Env: st.Env, Timeout: time.Duration(st.Timeout),
		}, tail)
		<-s.sem

		s.mu.Lock()
		att.Finished, att.Exit, att.TimedOut, att.Output = s.now(), res.Exit, res.TimedOut, tail.String()
		if res.Err != nil {
			att.Error = res.Err.Error()
		}
		delete(sv.tails, st.ID)
		final := ""
		switch {
		case res.OK():
			final = history.OK
		case ctx.Err() != nil:
			final = history.Cancelled
		case attempt > *st.Retries:
			final = history.Failed
		}
		if final != "" {
			stop.Status, stop.Finished = final, att.Finished
		} else {
			stop.Status = history.Retrying
		}
		s.publishLocked(Event{Kind: "trip", Trip: sv.trip.Clone()})
		s.mu.Unlock()
		if final != "" {
			if final == history.Failed {
				s.log.Warn("station failed", "trip", sv.trip.ID, "station", st.ID, "exit", res.Exit, "err", att.Error)
			}
			return final
		}

		wait := min(time.Duration(st.Backoff)<<(attempt-1), MaxBackoff)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			s.mu.Lock()
			stop.Status, stop.Finished = history.Cancelled, s.now()
			s.publishLocked(Event{Kind: "trip", Trip: sv.trip.Clone()})
			s.mu.Unlock()
			return history.Cancelled
		}
	}
}

// finish settles the trip's state, files it and departs whatever follows.
func (s *Scheduler) finish(ctx context.Context, l *config.Line, sv *service) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := sv.trip
	t.Finished = s.now()
	t.Status = history.OK
	for _, st := range t.Stops {
		if st.Status == history.Failed && !st.AllowFailure {
			t.Status = history.Failed
		}
	}
	if ctx.Err() != nil && t.Status == history.OK && slices.ContainsFunc(t.Stops, func(st *history.Stop) bool {
		return st.Status == history.Cancelled
	}) {
		t.Status = history.Cancelled
		if sv.byHand {
			t.Note = "cancelled by hand"
		} else {
			t.Note = "scheduler stopped"
		}
	}
	sv.cancel()
	delete(s.active, l.ID)
	s.record(t)
	s.publishLocked(Event{Kind: "trip", Trip: t.Clone()})
	s.log.Info("arrived", "trip", t.ID, "status", t.Status, "took", t.Duration(t.Finished).Round(time.Millisecond))

	if s.ctx.Err() != nil {
		return
	}
	if t.Status == history.OK {
		for _, f := range s.net.Followers(l.ID) {
			if !s.paused[f.ID] {
				s.departLocked(f, ByFollow+l.ID, t.Finished)
			}
		}
	}
	if q := s.queued[l.ID]; len(q) > 0 {
		s.queued[l.ID] = q[1:]
		s.departLocked(l, q[0].trigger, q[0].due)
	}
}

// Active returns the trips in service.
func (s *Scheduler) Active() []*history.Trip {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*history.Trip, 0, len(s.active))
	for _, sv := range s.active {
		out = append(out, sv.trip.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

// InService returns a line's running trip, or nil.
func (s *Scheduler) InService(line string) *history.Trip {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sv := s.active[line]; sv != nil {
		return sv.trip.Clone()
	}
	return nil
}

// Trip finds a trip in service or in history.
func (s *Scheduler) Trip(id string) *history.Trip {
	s.mu.Lock()
	for _, sv := range s.active {
		if sv.trip.ID == id {
			t := sv.trip.Clone()
			s.mu.Unlock()
			return t
		}
	}
	s.mu.Unlock()
	return s.hist.Get(id)
}

// Output returns a station's output in a trip: live for a running
// attempt, otherwise the last attempt's.
func (s *Scheduler) Output(tripID, station string) (string, bool) {
	s.mu.Lock()
	for _, sv := range s.active {
		if sv.trip.ID != tripID {
			continue
		}
		if tail := sv.tails[station]; tail != nil {
			s.mu.Unlock()
			return tail.String(), true
		}
	}
	s.mu.Unlock()
	t := s.Trip(tripID)
	if t == nil {
		return "", false
	}
	st := t.Stop(station)
	if st == nil {
		return "", false
	}
	if len(st.Attempts) == 0 {
		return "", true
	}
	return st.Attempts[len(st.Attempts)-1].Output, true
}

// Departure is an upcoming scheduled or queued trip.
type Departure struct {
	Line    string    `json:"line"`
	Due     time.Time `json:"due"`
	Trigger string    `json:"trigger"`
	// Queued departures leave when the trip in service arrives.
	Queued bool `json:"queued,omitempty"`
	Paused bool `json:"paused,omitempty"`
}

// Departures lists the next n departures across the network: queued ones
// first, then scheduled ones in time order. Suspended lines are included
// and marked, the way a board shows a cancelled service.
func (s *Scheduler) Departures(n int) []Departure {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var out []Departure
	for _, l := range s.net.Lines {
		for _, q := range s.queued[l.ID] {
			out = append(out, Departure{Line: l.ID, Due: q.due, Trigger: q.trigger, Queued: true})
		}
	}
	var sched []Departure
	for _, l := range s.net.Lines {
		if l.Sched() == nil {
			continue
		}
		t, ok := s.next[l.ID]
		if !ok {
			t = l.Sched().Next(now)
		}
		for i := 0; i < n && !t.IsZero(); i++ {
			sched = append(sched, Departure{Line: l.ID, Due: t, Trigger: BySchedule, Paused: s.paused[l.ID]})
			t = l.Sched().Next(t)
		}
	}
	sort.SliceStable(sched, func(i, j int) bool { return sched[i].Due.Before(sched[j].Due) })
	out = append(out, sched...)
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// Next is a line's next scheduled departure, zero if it has no schedule.
func (s *Scheduler) Next(line string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.next[line]; ok {
		return t
	}
	if l := s.net.Line(line); l != nil && l.Sched() != nil {
		return l.Sched().Next(s.now())
	}
	return time.Time{}
}

// Queued is how many departures wait behind a line's running trip.
func (s *Scheduler) Queued(line string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queued[line])
}

// Subscribe returns a channel of events and a function that ends the
// subscription. A subscriber that falls behind misses events rather than
// slowing trips down.
func (s *Scheduler) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
	}
}

func (s *Scheduler) publishLocked(ev Event) {
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}
