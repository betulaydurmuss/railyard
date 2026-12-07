// Package history defines trips (one run of a line) and keeps the finished
// ones in memory and in an append-only file.
package history

import (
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
