// Package config loads and validates a railyard network: lines (pipelines)
// made of stations (commands) that depend on one another.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/betulaydurmuss/railyard/internal/cron"
)

// Duration is a time.Duration written as "90s" or "5m" in JSON.
type Duration time.Duration

// UnmarshalJSON accepts a duration string.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New(`want a duration string such as "5m"`)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON writes the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// Network is a whole configuration file.
type Network struct {
	Name     string `json:"name"`
	Timezone string `json:"timezone,omitempty"`
	// MaxParallel bounds how many stations run at once across all lines.
	MaxParallel int `json:"max_parallel,omitempty"`
	// Defaults apply to every station that leaves a value unset.
	Defaults Defaults `json:"defaults"`
	Lines    []*Line  `json:"lines"`

	loc *time.Location
}

// Defaults are station settings shared across the network.
type Defaults struct {
	Timeout Duration          `json:"timeout,omitempty"`
	Retries int               `json:"retries,omitempty"`
	Backoff Duration          `json:"backoff,omitempty"`
	Dir     string            `json:"dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Line is a pipeline. It departs on its schedule, after other lines
// arrive, or when dispatched by hand.
type Line struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Color    string `json:"color"`
	Schedule string `json:"schedule,omitempty"`
	// Follows lists lines whose successful arrival dispatches this one.
	Follows []string `json:"follows,omitempty"`
	// Overlap decides what happens when a departure is due while the
	// previous trip is still running: "skip" (default) or "queue".
	Overlap  string     `json:"overlap,omitempty"`
	Paused   bool       `json:"paused,omitempty"`
	Stations []*Station `json:"stations"`

	sched cron.Schedule
	order []*Station
}

// Station is one command on a line.
type Station struct {
	ID   string   `json:"id"`
	Name string   `json:"name,omitempty"`
	Run  []string `json:"run"`
	// Shell runs Run[0] through the platform shell instead of directly.
	Shell   bool              `json:"shell,omitempty"`
	After   []string          `json:"after,omitempty"`
	Dir     string            `json:"dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Timeout Duration          `json:"timeout,omitempty"`
	Retries *int              `json:"retries,omitempty"`
	Backoff Duration          `json:"backoff,omitempty"`
	// AllowFailure lets the line continue past a failed station.
	AllowFailure bool `json:"allow_failure,omitempty"`
}

// Limits on what a configuration may ask for.
const (
	MaxLines        = 64
	MaxStations     = 64
	MaxRetries      = 10
	DefaultTimeout  = 10 * time.Minute
	DefaultBackoff  = 5 * time.Second
	DefaultParallel = 4
)

var (
	idPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// Palette gives lines without a colour one, in order.
var Palette = []string{"#e1251b", "#0098d4", "#00a650", "#f7a800", "#9b4f96", "#ef7b10", "#894e24", "#f49ac1", "#00afad", "#6a7278"}

// Load reads and validates a file.
func Load(path string) (*Network, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the operator names the file
	if err != nil {
		return nil, err
	}
	n, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

// Parse decodes and validates a configuration. Unknown keys are errors so
// that a typo never silently disables a setting.
func Parse(b []byte) (*Network, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var n Network
	if err := dec.Decode(&n); err != nil {
		return nil, err
	}
	if err := n.Validate(); err != nil {
		return nil, err
	}
	return &n, nil
}

// Validate checks the network, fills defaults and orders each line's
// stations. Every problem is reported, not just the first.
func (n *Network) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	n.loc = time.UTC
	if n.Timezone != "" {
		loc, err := time.LoadLocation(n.Timezone)
		if err != nil {
			bad("timezone %q: %v", n.Timezone, err)
		} else {
			n.loc = loc
		}
	}
	if n.Name == "" {
		n.Name = "railyard"
	}
	if n.MaxParallel <= 0 {
		n.MaxParallel = DefaultParallel
	}
	if n.Defaults.Timeout <= 0 {
		n.Defaults.Timeout = Duration(DefaultTimeout)
	}
	if n.Defaults.Backoff <= 0 {
		n.Defaults.Backoff = Duration(DefaultBackoff)
	}
	if n.Defaults.Retries < 0 || n.Defaults.Retries > MaxRetries {
		bad("defaults: retries must be 0-%d", MaxRetries)
	}
	if len(n.Lines) == 0 {
		bad("no lines")
	}
	if len(n.Lines) > MaxLines {
		bad("%d lines: at most %d", len(n.Lines), MaxLines)
	}
	ids := map[string]*Line{}
	for i, l := range n.Lines {
		if l == nil {
			bad("line %d is empty", i+1)
			continue
		}
		where := fmt.Sprintf("line %q", l.ID)
		if !idPattern.MatchString(l.ID) {
			bad("line %d: id %q must be lowercase letters, digits and dashes", i+1, l.ID)
		}
		if ids[l.ID] != nil {
			bad("%s: duplicate id", where)
		}
		ids[l.ID] = l
		if l.Name == "" {
			l.Name = l.ID
		}
		if l.Color == "" {
			l.Color = Palette[i%len(Palette)]
		} else if !colorPattern.MatchString(l.Color) {
			bad("%s: color %q must look like #e1251b", where, l.Color)
		}
		switch l.Overlap {
		case "":
			l.Overlap = "skip"
		case "skip", "queue":
		default:
			bad("%s: overlap %q must be skip or queue", where, l.Overlap)
		}
		l.sched = nil
		if l.Schedule != "" {
			s, err := cron.Parse(l.Schedule, n.loc)
			if err != nil {
				bad("%s: schedule: %v", where, err)
			}
			l.sched = s
		}
		n.validateStations(l, bad)
	}
	for _, l := range n.Lines {
		if l == nil {
			continue
		}
		for _, f := range l.Follows {
			switch {
			case f == l.ID:
				bad("line %q follows itself", l.ID)
			case ids[f] == nil:
				bad("line %q follows unknown line %q", l.ID, f)
			}
		}
	}
	if cyc := followCycle(n.Lines); cyc != nil {
		bad("lines follow each other in a loop: %s", strings.Join(cyc, " -> "))
	}
	return errors.Join(errs...)
}

func (n *Network) validateStations(l *Line, bad func(string, ...any)) {
	where := fmt.Sprintf("line %q", l.ID)
	if len(l.Stations) == 0 {
		bad("%s: no stations", where)
		return
	}
	if len(l.Stations) > MaxStations {
		bad("%s: %d stations, at most %d", where, len(l.Stations), MaxStations)
	}
	seen := map[string]*Station{}
	for i, s := range l.Stations {
		if s == nil {
			bad("%s: station %d is empty", where, i+1)
			continue
		}
		at := fmt.Sprintf("%s station %q", where, s.ID)
		if !idPattern.MatchString(s.ID) {
			bad("%s: station %d id %q must be lowercase letters, digits and dashes", where, i+1, s.ID)
		}
		if seen[s.ID] != nil {
			bad("%s: duplicate id", at)
		}
		seen[s.ID] = s
		if s.Name == "" {
			s.Name = s.ID
		}
		if len(s.Run) == 0 || s.Run[0] == "" {
			bad("%s: run is empty", at)
		}
		if s.Shell && len(s.Run) != 1 {
			bad("%s: with shell, run is a single command string", at)
		}
		if s.Timeout <= 0 {
			s.Timeout = n.Defaults.Timeout
		}
		if s.Backoff <= 0 {
			s.Backoff = n.Defaults.Backoff
		}
		if s.Retries == nil {
			r := n.Defaults.Retries
			s.Retries = &r
		} else if *s.Retries < 0 || *s.Retries > MaxRetries {
			bad("%s: retries must be 0-%d", at, MaxRetries)
		}
		if s.Dir == "" {
			s.Dir = n.Defaults.Dir
		}
		if len(n.Defaults.Env) > 0 {
			env := make(map[string]string, len(n.Defaults.Env)+len(s.Env))
			for k, v := range n.Defaults.Env {
				env[k] = v
			}
			for k, v := range s.Env {
				env[k] = v
			}
			s.Env = env
		}
	}
	for _, s := range l.Stations {
		if s == nil {
			continue
		}
		for _, a := range s.After {
			switch {
			case a == s.ID:
				bad("%s station %q waits for itself", where, s.ID)
			case seen[a] == nil:
				bad("%s station %q waits for unknown station %q", where, s.ID, a)
			}
		}
	}
	order, cyc := topo(l.Stations)
	if cyc != nil {
		bad("%s: stations wait for each other in a loop: %s", where, strings.Join(cyc, " -> "))
		return
	}
	l.order = order
}

// topo orders stations so each comes after everything it waits for; ties
// keep file order. On a cycle it returns the stations that form it.
func topo(stations []*Station) ([]*Station, []string) {
	byID := map[string]*Station{}
	for _, s := range stations {
		if s != nil {
			byID[s.ID] = s
		}
	}
	const (
		white = iota
		grey
		black
	)
	state := map[string]int{}
	var out []*Station
	var stack []string
	var cycle []string
	var visit func(s *Station) bool
	visit = func(s *Station) bool {
		switch state[s.ID] {
		case black:
			return true
		case grey:
			i := slices.Index(stack, s.ID)
			cycle = append(slices.Clone(stack[i:]), s.ID)
			return false
		}
		state[s.ID] = grey
		stack = append(stack, s.ID)
		for _, a := range s.After {
			if d := byID[a]; d != nil && !visit(d) {
				return false
			}
		}
		stack = stack[:len(stack)-1]
		state[s.ID] = black
		out = append(out, s)
		return true
	}
	for _, s := range stations {
		if s != nil && !visit(s) {
			return nil, cycle
		}
	}
	return out, nil
}

func followCycle(lines []*Line) []string {
	var ss []*Station
	for _, l := range lines {
		if l != nil {
			ss = append(ss, &Station{ID: l.ID, After: l.Follows})
		}
	}
	_, cyc := topo(ss)
	return cyc
}

// Location is the zone schedules are read in.
func (n *Network) Location() *time.Location {
	if n.loc == nil {
		return time.UTC
	}
	return n.loc
}

// Line finds a line by id.
func (n *Network) Line(id string) *Line {
	for _, l := range n.Lines {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// Followers lists the lines that depart when id arrives.
func (n *Network) Followers(id string) []*Line {
	var out []*Line
	for _, l := range n.Lines {
		if slices.Contains(l.Follows, id) {
			out = append(out, l)
		}
	}
	return out
}

// Sched is the parsed schedule, or nil for a line without one.
func (l *Line) Sched() cron.Schedule { return l.sched }

// Order lists stations so that each follows everything it waits for.
func (l *Line) Order() []*Station { return l.order }

// Station finds a station by id.
func (l *Line) Station(id string) *Station {
	for _, s := range l.Stations {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// Tracks assigns each station a depth (the longest chain of waits before
// it) and a lane within that depth, for drawing the line as a map.
func (l *Line) Tracks() map[string][2]int {
	depth := map[string]int{}
	lanes := map[int]int{}
	out := map[string][2]int{}
	for _, s := range l.order {
		d := 0
		for _, a := range s.After {
			if depth[a]+1 > d {
				d = depth[a] + 1
			}
		}
		depth[s.ID] = d
		out[s.ID] = [2]int{d, lanes[d]}
		lanes[d]++
	}
	return out
}
