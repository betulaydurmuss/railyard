// Package cron parses schedule expressions and computes their next run.
//
// Five-field expressions (minute hour day-of-month month day-of-week) follow
// the usual cron rules: lists, ranges, steps, month and weekday names, and
// when both day fields are restricted a day matches if either does. The
// macros @hourly, @daily (@midnight), @weekly, @monthly and @yearly
// (@annually) are accepted, as is "@every <duration>" for fixed intervals.
package cron

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule reports the first activation strictly after a given time.
type Schedule interface {
	Next(after time.Time) time.Time
	String() string
}

type field struct {
	name     string
	min, max int
	names    map[string]int
}

var fields = [5]field{
	{name: "minute", min: 0, max: 59},
	{name: "hour", min: 0, max: 23},
	{name: "day of month", min: 1, max: 31},
	{name: "month", min: 1, max: 12, names: map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}},
	{name: "day of week", min: 0, max: 7, names: map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}},
}

var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// MinEvery is the shortest interval "@every" accepts.
const MinEvery = time.Second

// Parse reads an expression. Times are interpreted in loc; nil means UTC.
func Parse(expr string, loc *time.Location) (Schedule, error) {
	if loc == nil {
		loc = time.UTC
	}
	src := strings.TrimSpace(expr)
	if src == "" {
		return nil, errors.New("empty schedule")
	}
	if rest, ok := strings.CutPrefix(src, "@every "); ok {
		d, err := time.ParseDuration(strings.TrimSpace(rest))
		if err != nil {
			return nil, fmt.Errorf("@every: %w", err)
		}
		if d < MinEvery {
			return nil, fmt.Errorf("@every %s: shorter than %s", d, MinEvery)
		}
		return Every{D: d}, nil
	}
	body := src
	if m, ok := macros[strings.ToLower(src)]; ok {
		body = m
	} else if strings.HasPrefix(src, "@") {
		return nil, fmt.Errorf("unknown macro %q", src)
	}
	parts := strings.Fields(body)
	if len(parts) != 5 {
		return nil, fmt.Errorf("%q: want 5 fields (minute hour day month weekday), got %d", src, len(parts))
	}
	s := &Spec{expr: src, loc: loc}
	sets := [5]*uint64{&s.minute, &s.hour, &s.dom, &s.month, &s.dow}
	for i, p := range parts {
		bits, err := parseField(p, fields[i])
		if err != nil {
			return nil, fmt.Errorf("%s field %q: %w", fields[i].name, p, err)
		}
		*sets[i] = bits
	}
	if s.dow&(1<<7) != 0 {
		s.dow |= 1 // 7 is another name for Sunday
		s.dow &^= 1 << 7
	}
	s.domStar = parts[2] == "*" || parts[2] == "?"
	s.dowStar = parts[4] == "*" || parts[4] == "?"
	if s.dom != 0 && !possible(s.dom, s.month) {
		return nil, fmt.Errorf("%q never runs: no chosen month has those days", src)
	}
	return s, nil
}

// MustParse is Parse for expressions known to be valid.
func MustParse(expr string) Schedule {
	s, err := Parse(expr, nil)
	if err != nil {
		panic(err)
	}
	return s
}

func parseField(src string, f field) (uint64, error) {
	var bits uint64
	for _, item := range strings.Split(src, ",") {
		if item == "" {
			return 0, errors.New("empty list item")
		}
		rng, stepSrc, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepSrc)
			if err != nil || n <= 0 {
				return 0, fmt.Errorf("bad step %q", stepSrc)
			}
			step = n
		}
		lo, hi := f.min, f.max
		switch {
		case rng == "*" || rng == "?":
			if f.name == "day of week" {
				hi = 6
			}
		default:
			a, b, isRange := strings.Cut(rng, "-")
			var err error
			if lo, err = value(a, f); err != nil {
				return 0, err
			}
			hi = lo
			if isRange {
				if hi, err = value(b, f); err != nil {
					return 0, err
				}
				if hi < lo {
					return 0, fmt.Errorf("range %s runs backwards", rng)
				}
			} else if hasStep {
				hi = f.max
			}
		}
		for v := lo; v <= hi; v += step {
			bits |= 1 << uint(v) //nolint:gosec // v is within 0..59
		}
	}
	return bits, nil
}

func value(src string, f field) (int, error) {
	if n, ok := f.names[strings.ToLower(src)]; ok {
		return n, nil
	}
	n, err := strconv.Atoi(src)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", src)
	}
	if n < f.min || n > f.max {
		return 0, fmt.Errorf("%d is outside %d-%d", n, f.min, f.max)
	}
	return n, nil
}

// daysIn holds the longest length of each month (February in a leap year).
var daysIn = [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

// possible reports whether some chosen month has some chosen day.
func possible(dom, month uint64) bool {
	for m := 1; m <= 12; m++ {
		if month&(1<<uint(m)) == 0 {
			continue
		}
		for d := 1; d <= daysIn[m]; d++ {
			if dom&(1<<uint(d)) != 0 {
				return true
			}
		}
	}
	return false
}

// Spec is a parsed five-field expression.
type Spec struct {
	expr                     string
	loc                      *time.Location
	minute, hour, dom, month uint64
	dow                      uint64
	domStar, dowStar         bool
}

func (s *Spec) String() string { return s.expr }

// Location is the zone the expression is read in.
func (s *Spec) Location() *time.Location { return s.loc }

func (s *Spec) dayMatches(t time.Time) bool {
	d := s.dom&(1<<uint(t.Day())) != 0
	w := s.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return w
	case s.dowStar:
		return d
	default:
		return d || w
	}
}

// Next walks forward field by field. Wall-clock times skipped by a
// daylight-saving jump are not run; times repeated by one run once.
func (s *Spec) Next(after time.Time) time.Time {
	orig := after.Location()
	t := after.In(s.loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if s.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, s.loc)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, s.loc)
			continue
		}
		if s.hour&(1<<uint(t.Hour())) == 0 {
			next := time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, s.loc)
			if !next.After(t) { // the clock fell back onto the same hour
				next = t.Add(time.Hour).Truncate(time.Hour)
			}
			t = next
			continue
		}
		if s.minute&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		if !t.After(after) || !wall(t).After(wall(after.In(s.loc))) {
			t = t.Add(time.Minute)
			continue
		}
		return t.In(orig)
	}
	return time.Time{}
}

// Every runs at a fixed interval, aligned to multiples of D since the
// Unix epoch so that restarts keep the same rhythm.
type Every struct{ D time.Duration }

func (e Every) String() string { return "@every " + e.D.String() }

// Next returns the first multiple of D after the given time.
func (e Every) Next(after time.Time) time.Time {
	n := after.UnixNano()
	d := int64(e.D)
	next := (n/d + 1) * d
	return time.Unix(0, next).In(after.Location())
}

// Upcoming lists the next n activations after t.
func Upcoming(s Schedule, t time.Time, n int) []time.Time {
	out := make([]time.Time, 0, n)
	for range n {
		t = s.Next(t)
		if t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out
}

// wall drops the zone offset, so the repeated hour of a daylight-saving
// change compares equal to its first pass.
func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}
