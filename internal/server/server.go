// Package server hosts the panel: a JSON API, a server-sent event stream
// and the embedded single-page UI.
package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/sched"
)

// Meta describes the running instance to the panel.
type Meta struct {
	Version  string    `json:"version"`
	Started  time.Time `json:"started"`
	Mode     string    `json:"mode"`
	Name     string    `json:"name"`
	Config   string    `json:"config"`
	Timezone string    `json:"timezone"`
	ReadOnly bool      `json:"read_only"`
}

// Options configure New.
type Options struct {
	Sched   *sched.Scheduler
	History *history.Store
	Log     *slog.Logger
	// Token, when set, must accompany every API request as a bearer token
	// or a token query parameter.
	Token string
	// ReadOnly refuses dispatch, cancel, pause and resume.
	ReadOnly  bool
	Meta      Meta
	Heartbeat time.Duration
	Now       func() time.Time
}

// Server is an http.Handler.
type Server struct {
	opt Options
	mux *http.ServeMux
}

// ActionHeader must be present on every request that changes something.
// Browsers cannot add it to a cross-site form or image request, so a page
// elsewhere cannot make the panel act.
const ActionHeader = "X-Railyard-Action"

// New wires the routes.
func New(opt Options) *Server {
	if opt.Heartbeat <= 0 {
		opt.Heartbeat = 15 * time.Second
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	opt.Meta.ReadOnly = opt.ReadOnly
	s := &Server{opt: opt, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	s.mux.Handle("GET /api/meta", s.guard(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.opt.Meta) }))
	s.mux.Handle("GET /api/network", s.guard(s.network))
	s.mux.Handle("GET /api/board", s.guard(s.board))
	s.mux.Handle("GET /api/status", s.guard(s.status))
	s.mux.Handle("GET /api/lines/{id}", s.guard(s.line))
	s.mux.Handle("GET /api/trips", s.guard(s.trips))
	s.mux.Handle("GET /api/trips/{id}", s.guard(s.trip))
	s.mux.Handle("GET /api/trips/{id}/output/{station}", s.guard(s.output))
	s.mux.Handle("GET /api/timeline", s.guard(s.timeline))
	s.mux.Handle("GET /api/stream", s.guard(s.stream))
	s.mux.Handle("POST /api/lines/{id}/dispatch", s.guard(s.action(s.dispatch)))
	s.mux.Handle("POST /api/lines/{id}/pause", s.guard(s.action(s.pause(true))))
	s.mux.Handle("POST /api/lines/{id}/resume", s.guard(s.action(s.pause(false))))
	s.mux.Handle("POST /api/trips/{id}/cancel", s.guard(s.action(s.cancel)))
	s.mux.Handle("GET /", uiHandler())
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	start := time.Now()
	s.mux.ServeHTTP(w, r)
	if s.opt.Log != nil && r.URL.Path != "/api/stream" {
		s.opt.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "took", time.Since(start))
	}
}

func (s *Server) guard(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.opt.Token != "" {
			got := r.URL.Query().Get("token")
			if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				got = v
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.opt.Token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="railyard"`)
				writeError(w, http.StatusUnauthorized, "missing or wrong token")
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	})
}

func (s *Server) action(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opt.ReadOnly {
			writeError(w, http.StatusForbidden, "the panel is read-only")
			return
		}
		if r.Header.Get(ActionHeader) == "" {
			writeError(w, http.StatusForbidden, "missing "+ActionHeader+" header")
			return
		}
		h(w, r)
	}
}

// LineView is a line as the panel draws it.
type LineView struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Color    string        `json:"color"`
	Schedule string        `json:"schedule,omitempty"`
	Follows  []string      `json:"follows,omitempty"`
	Overlap  string        `json:"overlap"`
	Paused   bool          `json:"paused"`
	Next     time.Time     `json:"next,omitzero"`
	Queued   int           `json:"queued,omitempty"`
	Level    string        `json:"level"`
	Last     *TripBrief    `json:"last,omitempty"`
	Service  *history.Trip `json:"in_service,omitempty"`
	Stations []StationView `json:"stations"`
}

// StationView is a station with its place on the map.
type StationView struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	After        []string `json:"after,omitempty"`
	Depth        int      `json:"depth"`
	Lane         int      `json:"lane"`
	Command      string   `json:"command"`
	Timeout      string   `json:"timeout"`
	Retries      int      `json:"retries"`
	AllowFailure bool     `json:"allow_failure,omitempty"`
}

// TripBrief is a trip without its stops.
type TripBrief struct {
	ID       string        `json:"id"`
	Line     string        `json:"line"`
	Number   int           `json:"number"`
	Trigger  string        `json:"trigger"`
	Due      time.Time     `json:"due"`
	Started  time.Time     `json:"started,omitzero"`
	Finished time.Time     `json:"finished,omitzero"`
	Status   string        `json:"status"`
	Note     string        `json:"note,omitempty"`
	Took     time.Duration `json:"took"`
	Delay    time.Duration `json:"delay"`
	Retried  bool          `json:"retried,omitempty"`
	// Failed names the stations that failed.
	Failed []string `json:"failed,omitempty"`
}

func brief(t *history.Trip, now time.Time) TripBrief {
	b := TripBrief{
		ID: t.ID, Line: t.Line, Number: t.Number, Trigger: t.Trigger, Due: t.Due,
		Started: t.Started, Finished: t.Finished, Status: t.Status, Note: t.Note,
		Took: t.Duration(now), Delay: t.Delay(), Retried: t.Retried(),
	}
	for _, st := range t.Stops {
		if st.Status == history.Failed {
			b.Failed = append(b.Failed, st.Station)
		}
	}
	return b
}

func briefs(ts []*history.Trip, now time.Time) []TripBrief {
	out := make([]TripBrief, len(ts))
	for i, t := range ts {
		out[i] = brief(t, now)
	}
	return out
}

func (s *Server) lineView(l *config.Line) LineView {
	sc := s.opt.Sched
	now := s.opt.Now()
	v := LineView{
		ID: l.ID, Name: l.Name, Color: l.Color, Schedule: l.Schedule, Follows: l.Follows,
		Overlap: l.Overlap, Paused: sc.Paused(l.ID), Next: sc.Next(l.ID), Queued: sc.Queued(l.ID),
		Service: sc.InService(l.ID),
	}
	recent := s.opt.History.Line(l.ID, history.Window)
	v.Level = history.Stats(recent).Level
	if v.Paused {
		v.Level = history.Suspended
	}
	if len(recent) > 0 {
		b := brief(recent[0], now)
		v.Last = &b
	}
	tracks := l.Tracks()
	for _, st := range l.Order() {
		cmd := strings.Join(st.Run, " ")
		v.Stations = append(v.Stations, StationView{
			ID: st.ID, Name: st.Name, After: st.After, Depth: tracks[st.ID][0], Lane: tracks[st.ID][1],
			Command: cmd, Timeout: time.Duration(st.Timeout).String(), Retries: *st.Retries, AllowFailure: st.AllowFailure,
		})
	}
	return v
}

func (s *Server) network(w http.ResponseWriter, _ *http.Request) {
	n := s.opt.Sched.Network()
	out := struct {
		Name        string     `json:"name"`
		MaxParallel int        `json:"max_parallel"`
		Lines       []LineView `json:"lines"`
	}{Name: n.Name, MaxParallel: n.MaxParallel}
	for _, l := range n.Lines {
		out.Lines = append(out.Lines, s.lineView(l))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) board(w http.ResponseWriter, r *http.Request) {
	n := intParam(r, "n", 12, 1, 100)
	now := s.opt.Now()
	deps := s.opt.Sched.Departures(n)
	if deps == nil {
		deps = []sched.Departure{}
	}
	writeJSON(w, http.StatusOK, struct {
		Now        time.Time         `json:"now"`
		Departures []sched.Departure `json:"departures"`
		InService  []TripBrief       `json:"in_service"`
		Arrivals   []TripBrief       `json:"arrivals"`
	}{now, deps, briefs(s.opt.Sched.Active(), now), briefs(s.opt.History.Recent(n), now)})
}

// StatusRow is one line on the service status board.
type StatusRow struct {
	Line   string            `json:"line"`
	Stats  history.LineStats `json:"stats"`
	Recent []TripBrief       `json:"recent"`
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	now := s.opt.Now()
	var rows []StatusRow
	for _, l := range s.opt.Sched.Network().Lines {
		ts := s.opt.History.Line(l.ID, 0)
		st := history.Stats(ts)
		if s.opt.Sched.Paused(l.ID) {
			st.Level = history.Suspended
		}
		recent := ts
		if len(recent) > history.Window {
			recent = recent[:history.Window]
		}
		rows = append(rows, StatusRow{Line: l.ID, Stats: st, Recent: briefs(recent, now)})
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) line(w http.ResponseWriter, r *http.Request) {
	l := s.opt.Sched.Network().Line(r.PathValue("id"))
	if l == nil {
		writeError(w, http.StatusNotFound, "no such line")
		return
	}
	now := s.opt.Now()
	trips := s.opt.History.Line(l.ID, 0)
	var upcoming []time.Time
	if sc := l.Sched(); sc != nil {
		t := s.opt.Sched.Next(l.ID)
		for range 12 {
			if t.IsZero() {
				break
			}
			upcoming = append(upcoming, t)
			t = sc.Next(t)
		}
	}
	recent := trips
	if len(recent) > 60 {
		recent = recent[:60]
	}
	writeJSON(w, http.StatusOK, struct {
		Line      LineView          `json:"line"`
		Stats     history.LineStats `json:"stats"`
		Upcoming  []time.Time       `json:"upcoming"`
		Trips     []TripBrief       `json:"trips"`
		Followers []string          `json:"followers"`
	}{s.lineView(l), history.Stats(trips), nonNil(upcoming), briefs(recent, now), lineIDs(s.opt.Sched.Network().Followers(l.ID))})
}

func lineIDs(ls []*config.Line) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.ID)
	}
	return out
}

func (s *Server) trips(w http.ResponseWriter, r *http.Request) {
	n := intParam(r, "n", 50, 1, 500)
	now := s.opt.Now()
	var ts []*history.Trip
	if line := r.URL.Query().Get("line"); line != "" {
		ts = s.opt.History.Line(line, n)
	} else {
		ts = s.opt.History.Recent(n)
	}
	writeJSON(w, http.StatusOK, briefs(ts, now))
}

func (s *Server) trip(w http.ResponseWriter, r *http.Request) {
	t := s.opt.Sched.Trip(r.PathValue("id"))
	if t == nil {
		writeError(w, http.StatusNotFound, "no such trip")
		return
	}
	for _, st := range t.Stops {
		for _, a := range st.Attempts {
			a.Output = "" // fetched per station
		}
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) output(w http.ResponseWriter, r *http.Request) {
	out, ok := s.opt.Sched.Output(r.PathValue("id"), r.PathValue("station"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such trip or station")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(out))
}

// Run is one trip on the time-distance diagram: when it reached and left
// each station.
type Run struct {
	Trip   string     `json:"trip"`
	Line   string     `json:"line"`
	Status string     `json:"status"`
	Stops  []RunPoint `json:"stops"`
}

// RunPoint is a station's span within a trip.
type RunPoint struct {
	Station string    `json:"station"`
	Status  string    `json:"status"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
}

func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	hours := intParam(r, "hours", 6, 1, 24*14)
	now := s.opt.Now()
	since := now.Add(-time.Duration(hours) * time.Hour)
	ts := s.opt.History.Since(since)
	ts = append(ts, s.opt.Sched.Active()...)
	line := r.URL.Query().Get("line")
	runs := []Run{}
	for _, t := range ts {
		if line != "" && t.Line != line {
			continue
		}
		run := Run{Trip: t.ID, Line: t.Line, Status: t.Status}
		for _, st := range t.Stops {
			if st.Started.IsZero() {
				continue
			}
			to := st.Finished
			if to.IsZero() {
				to = now
			}
			run.Stops = append(run.Stops, RunPoint{st.Station, st.Status, st.Started, to})
		}
		if len(run.Stops) > 0 {
			runs = append(runs, run)
		}
	}
	writeJSON(w, http.StatusOK, struct {
		From time.Time `json:"from"`
		To   time.Time `json:"to"`
		Runs []Run     `json:"runs"`
	}{since, now, runs})
}

func (s *Server) dispatch(w http.ResponseWriter, r *http.Request) {
	t, err := s.opt.Sched.Dispatch(r.PathValue("id"))
	switch {
	case errors.Is(err, sched.ErrNoLine):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case t == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
	default:
		writeJSON(w, http.StatusAccepted, brief(t, s.opt.Now()))
	}
}

func (s *Server) pause(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.opt.Sched.Pause(r.PathValue("id"), paused); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"paused": paused})
	}
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	if err := s.opt.Sched.Cancel(r.PathValue("id")); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "cancelling"})
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	events, cancel := s.opt.Sched.Subscribe()
	defer cancel()
	if err := sse(w, "hello", map[string]any{"now": s.opt.Now(), "in_service": len(s.opt.Sched.Active())}); err != nil {
		return
	}
	fl.Flush()
	beat := time.NewTicker(s.opt.Heartbeat)
	defer beat.Stop()
	now := s.opt.Now
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if _, err := fmt.Fprint(w, ": beat\n\n"); err != nil {
				return
			}
		case ev, ok := <-events:
			if !ok {
				return
			}
			var err error
			if ev.Kind == "trip" {
				err = sse(w, "trip", struct {
					TripBrief
					Stops []*history.Stop `json:"stops"`
				}{brief(ev.Trip, now()), stripOutput(ev.Trip.Clone().Stops)})
			} else {
				err = sse(w, ev.Kind, map[string]string{"line": ev.Line})
			}
			if err != nil {
				return
			}
		}
		fl.Flush()
	}
}

// stripOutput blanks the output of a copy; events are shared between
// subscribers and must not be changed.
func stripOutput(stops []*history.Stop) []*history.Stop {
	for _, st := range stops {
		for _, a := range st.Attempts {
			a.Output = ""
		}
	}
	return stops
}

func sse(w http.ResponseWriter, event string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	return err
}

func intParam(r *http.Request, name string, def, lo, hi int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	return min(max(v, lo), hi)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
