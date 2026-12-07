// Package history defines trips (one run of a line) and keeps the finished
// ones in memory and in an append-only file.
package history

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

// Trip and stop states.
const (
	Waiting   = "waiting"
	Running   = "running"
	Retrying  = "retrying"
	OK        = "ok"
	Failed    = "failed"
	Skipped   = "skipped"
	Cancelled = "cancelled"
)

// Done reports whether a state is final.
func Done(status string) bool {
	switch status {
	case OK, Failed, Skipped, Cancelled:
		return true
	}
	return false
}

// Trip is one run of a line.
type Trip struct {
	ID       string    `json:"id"`
	Line     string    `json:"line"`
	Number   int       `json:"number"`
	Trigger  string    `json:"trigger"`
	Due      time.Time `json:"due"`
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
	Status   string    `json:"status"`
	// Note explains a skipped or cancelled trip.
	Note  string  `json:"note,omitempty"`
	Stops []*Stop `json:"stops"`
}

// Stop is a station's part in a trip.
type Stop struct {
	Station  string     `json:"station"`
	Status   string     `json:"status"`
	Started  time.Time  `json:"started,omitzero"`
	Finished time.Time  `json:"finished,omitzero"`
	Attempts []*Attempt `json:"attempts,omitempty"`
	// AllowFailure is copied from the station so a failure that did not
	// stop the line can be drawn differently.
	AllowFailure bool `json:"allow_failure,omitempty"`
}

// Attempt is one execution of a station's command.
type Attempt struct {
	N        int       `json:"n"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Exit     int       `json:"exit"`
	TimedOut bool      `json:"timed_out,omitempty"`
	Error    string    `json:"error,omitempty"`
	Output   string    `json:"output,omitempty"`
}

// Duration is how long the trip ran, or has run so far.
func (t *Trip) Duration(now time.Time) time.Duration {
	if t.Started.IsZero() {
		return 0
	}
	if t.Finished.IsZero() {
		return now.Sub(t.Started)
	}
	return t.Finished.Sub(t.Started)
}

// Delay is how late the trip left compared with when it was due.
func (t *Trip) Delay() time.Duration {
	if t.Started.IsZero() || t.Due.IsZero() || t.Started.Before(t.Due) {
		return 0
	}
	return t.Started.Sub(t.Due)
}

// Retried reports whether any station needed more than one attempt.
func (t *Trip) Retried() bool {
	for _, s := range t.Stops {
		if len(s.Attempts) > 1 {
			return true
		}
	}
	return false
}

// Stop finds a station's stop.
func (t *Trip) Stop(station string) *Stop {
	for _, s := range t.Stops {
		if s.Station == station {
			return s
		}
	}
	return nil
}

// Clone copies the trip deeply, so a snapshot can leave the lock that
// guards the original.
func (t *Trip) Clone() *Trip {
	c := *t
	c.Stops = make([]*Stop, len(t.Stops))
	for i, s := range t.Stops {
		sc := *s
		sc.Attempts = make([]*Attempt, len(s.Attempts))
		for j, a := range s.Attempts {
			ac := *a
			sc.Attempts[j] = &ac
		}
		c.Stops[i] = &sc
	}
	return &c
}

// Store keeps finished trips, newest last, up to Keep per line.
type Store struct {
	mu    sync.RWMutex
	keep  int
	trips map[string][]*Trip
	byID  map[string]*Trip
	seq   map[string]int
	file  *os.File
	path  string
}

// DefaultKeep is how many trips per line stay in memory and on disk.
const DefaultKeep = 500

// Open loads dir/trips.jsonl, compacting it to the newest keep trips per
// line, and appends to it from then on. An empty dir keeps nothing on disk.
func Open(dir string, keep int) (*Store, error) {
	if keep <= 0 {
		keep = DefaultKeep
	}
	s := &Store{keep: keep, trips: map[string][]*Trip{}, byID: map[string]*Trip{}, seq: map[string]int{}}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	s.path = filepath.Join(dir, "trips.jsonl")
	f, err := os.Open(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		err = s.read(f)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.path, err)
		}
	}
	if err := s.rewrite(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) read(r io.Reader) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	line := 0
	for sc.Scan() {
		line++
		if len(sc.Bytes()) == 0 {
			continue
		}
		var t Trip
		if err := json.Unmarshal(sc.Bytes(), &t); err != nil {
			// A crash can leave half a line at the end; skip it.
			continue
		}
		if t.ID == "" || t.Line == "" {
			continue
		}
		s.add(&t)
	}
	return sc.Err()
}

// rewrite writes the kept trips to a fresh file and leaves it open for
// appending.
func (s *Store) rewrite() error {
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) //nolint:gosec // path built from the data directory
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, t := range s.sorted() {
		if err := enc.Encode(t); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.file, err = os.OpenFile(s.path, os.O_APPEND|os.O_WRONLY, 0o600)
	return err
}

func (s *Store) sorted() []*Trip {
	var all []*Trip
	for _, ts := range s.trips {
		all = append(all, ts...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Due.Before(all[j].Due) })
	return all
}

func (s *Store) add(t *Trip) {
	if old := s.byID[t.ID]; old != nil {
		return
	}
	s.trips[t.Line] = append(s.trips[t.Line], t)
	ts := s.trips[t.Line]
	if len(ts) > s.keep {
		for _, gone := range ts[:len(ts)-s.keep] {
			delete(s.byID, gone.ID)
		}
		ts = slices.Clone(ts[len(ts)-s.keep:])
	}
	s.trips[t.Line] = ts
	s.byID[t.ID] = t
	if t.Number > s.seq[t.Line] {
		s.seq[t.Line] = t.Number
	}
}

// Add records a finished trip.
func (s *Store) Add(t *Trip) error {
	t = t.Clone()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(t)
	if s.file == nil {
		return nil
	}
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = s.file.Write(append(b, '\n'))
	return err
}

// NextNumber reserves the next trip number for a line.
func (s *Store) NextNumber(line string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq[line]++
	return s.seq[line]
}

// Get finds a trip by id.
func (s *Store) Get(id string) *Trip {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if t := s.byID[id]; t != nil {
		return t.Clone()
	}
	return nil
}

// Line returns up to n of a line's trips, newest first. n <= 0 means all.
func (s *Store) Line(line string, n int) []*Trip {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ts := s.trips[line]
	if n <= 0 || n > len(ts) {
		n = len(ts)
	}
	out := make([]*Trip, 0, n)
	for i := len(ts) - 1; i >= len(ts)-n; i-- {
		out = append(out, ts[i].Clone())
	}
	return out
}

// Recent returns up to n trips across all lines, newest first.
func (s *Store) Recent(n int) []*Trip {
	s.mu.RLock()
	all := s.sorted()
	s.mu.RUnlock()
	slices.Reverse(all)
	if n > 0 && n < len(all) {
		all = all[:n]
	}
	out := make([]*Trip, len(all))
	for i, t := range all {
		out[i] = t.Clone()
	}
	return out
}

// Since returns trips due at or after t, oldest first.
func (s *Store) Since(t time.Time) []*Trip {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Trip
	for _, tr := range s.sorted() {
		if !tr.Due.Before(t) {
			out = append(out, tr.Clone())
		}
	}
	return out
}

// Close closes the file.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}
