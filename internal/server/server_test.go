package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/runner"
	"github.com/betulaydurmuss/railyard/internal/sched"
)

type quick struct{}

func (quick) Run(ctx context.Context, j runner.Job, out io.Writer) runner.Result {
	io.WriteString(out, "hello from "+j.Station+"\n")
	if j.Station == "slow" {
		select {
		case <-ctx.Done():
			return runner.Result{Exit: -1, Err: ctx.Err()}
		case <-time.After(10 * time.Second):
		}
	}
	return runner.Result{}
}

const net = `{"name": "test yard", "lines": [
  {"id": "build", "schedule": "@hourly", "stations": [
    {"id": "a", "run": ["make", "a"]},
    {"id": "b", "run": ["make", "b"], "after": ["a"]}
  ]},
  {"id": "ship", "follows": ["build"], "stations": [{"id": "slow", "run": ["ship"]}]}
]}`

func setup(t *testing.T, opt Options) (*httptest.Server, *sched.Scheduler) {
	t.Helper()
	n, err := config.Parse([]byte(net))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := history.Open("", 0)
	sc := sched.New(sched.Options{Network: n, Runner: quick{}, History: h})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { sc.Run(ctx); close(done) }()
	for sc.Next("build").IsZero() {
		time.Sleep(time.Millisecond)
	}
	opt.Sched, opt.History, opt.Heartbeat = sc, h, 50*time.Millisecond
	ts := httptest.NewServer(New(opt))
	t.Cleanup(func() { ts.Close(); cancel(); <-done })
	return ts, sc
}

func get(t *testing.T, url string, v any) *http.Response {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if v != nil && res.StatusCode == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func post(t *testing.T, url string, header bool) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, nil)
	if header {
		req.Header.Set(ActionHeader, "1")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func TestReadAPI(t *testing.T) {
	ts, sc := setup(t, Options{Meta: Meta{Name: "test yard"}})
	if _, err := sc.Dispatch("build"); err != nil {
		t.Fatal(err)
	}
	for sc.InService("build") != nil || sc.InService("ship") == nil {
		time.Sleep(5 * time.Millisecond)
	}

	var nw struct {
		Name  string     `json:"name"`
		Lines []LineView `json:"lines"`
	}
	get(t, ts.URL+"/api/network", &nw)
	if nw.Name != "test yard" || len(nw.Lines) != 2 || nw.Lines[0].Stations[1].Depth != 1 || nw.Lines[0].Stations[0].Command != "make a" {
		t.Fatalf("%+v", nw)
	}
	if nw.Lines[0].Last == nil || nw.Lines[0].Level != history.GoodService || nw.Lines[1].Service == nil {
		t.Fatalf("build last %+v, ship in service %v", nw.Lines[0].Last, nw.Lines[1].Service)
	}

	var board struct {
		Departures []sched.Departure `json:"departures"`
		InService  []TripBrief       `json:"in_service"`
		Arrivals   []TripBrief       `json:"arrivals"`
	}
	get(t, ts.URL+"/api/board?n=3", &board)
	if len(board.Departures) != 3 || len(board.InService) != 1 || len(board.Arrivals) != 1 || board.Arrivals[0].ID != "build-1" {
		t.Fatalf("%+v", board)
	}

	var line struct {
		Upcoming  []time.Time `json:"upcoming"`
		Trips     []TripBrief `json:"trips"`
		Followers []string    `json:"followers"`
	}
	get(t, ts.URL+"/api/lines/build", &line)
	if len(line.Upcoming) != 12 || len(line.Trips) != 1 || line.Followers[0] != "ship" {
		t.Fatalf("%+v", line)
	}
	if res := get(t, ts.URL+"/api/lines/nope", nil); res.StatusCode != http.StatusNotFound {
		t.Fatal(res.Status)
	}

	var trip history.Trip
	get(t, ts.URL+"/api/trips/build-1", &trip)
	if trip.Status != history.OK || len(trip.Stops) != 2 || trip.Stops[0].Attempts[0].Output != "" {
		t.Fatalf("%+v", trip)
	}
	res, _ := http.Get(ts.URL + "/api/trips/build-1/output/b")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "hello from b\n" {
		t.Fatalf("output %q", body)
	}
	if res := get(t, ts.URL+"/api/trips/build-1/output/zz", nil); res.StatusCode != http.StatusNotFound {
		t.Fatal(res.Status)
	}

	var rows []StatusRow
	get(t, ts.URL+"/api/status", &rows)
	if len(rows) != 2 || rows[0].Stats.OK != 1 {
		t.Fatalf("%+v", rows)
	}
	var tl struct {
		Runs []Run `json:"runs"`
	}
	get(t, ts.URL+"/api/timeline?hours=1", &tl)
	if len(tl.Runs) != 2 || len(tl.Runs[0].Stops) != 2 {
		t.Fatalf("%+v", tl)
	}
	var list []TripBrief
	get(t, ts.URL+"/api/trips?line=build", &list)
	if len(list) != 1 {
		t.Fatalf("%+v", list)
	}
}

func TestActions(t *testing.T) {
	ts, sc := setup(t, Options{})
	if res := post(t, ts.URL+"/api/lines/ship/dispatch", false); res.StatusCode != http.StatusForbidden {
		t.Fatalf("without header: %s", res.Status)
	}
	if res := post(t, ts.URL+"/api/lines/ship/dispatch", true); res.StatusCode != http.StatusAccepted {
		t.Fatal(res.Status)
	}
	if res := post(t, ts.URL+"/api/lines/nope/dispatch", true); res.StatusCode != http.StatusNotFound {
		t.Fatal(res.Status)
	}
	if res := post(t, ts.URL+"/api/trips/ship-1/cancel", true); res.StatusCode != http.StatusAccepted {
		t.Fatal(res.Status)
	}
	if res := post(t, ts.URL+"/api/trips/ship-9/cancel", true); res.StatusCode != http.StatusConflict {
		t.Fatal(res.Status)
	}
	if res := post(t, ts.URL+"/api/lines/build/pause", true); res.StatusCode != http.StatusOK || !sc.Paused("build") {
		t.Fatal(res.Status)
	}
	if res := post(t, ts.URL+"/api/lines/build/resume", true); res.StatusCode != http.StatusOK || sc.Paused("build") {
		t.Fatal(res.Status)
	}
}

func TestReadOnly(t *testing.T) {
	ts, _ := setup(t, Options{ReadOnly: true})
	if res := post(t, ts.URL+"/api/lines/build/dispatch", true); res.StatusCode != http.StatusForbidden {
		t.Fatal(res.Status)
	}
	var m Meta
	get(t, ts.URL+"/api/meta", &m)
	if !m.ReadOnly {
		t.Fatal("meta should say read-only")
	}
}

func TestToken(t *testing.T) {
	ts, _ := setup(t, Options{Token: "s3cret"})
	if res := get(t, ts.URL+"/api/meta", nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatal(res.Status)
	}
	if res := get(t, ts.URL+"/api/meta?token=s3cret", nil); res.StatusCode != http.StatusOK {
		t.Fatal(res.Status)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/meta", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	res, _ := http.DefaultClient.Do(req)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatal(res.Status)
	}
	if res := get(t, ts.URL+"/healthz", nil); res.StatusCode != http.StatusOK {
		t.Fatal("health should stay open")
	}
	if res := get(t, ts.URL+"/", nil); res.StatusCode != http.StatusOK || res.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("ui")
	}
}

func TestStream(t *testing.T) {
	ts, sc := setup(t, Options{})
	res, err := http.Get(ts.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatal(ct)
	}
	sc2 := bufio.NewScanner(res.Body)
	var events []string
	dispatched := false
	deadline := time.After(10 * time.Second)
	lines := make(chan string)
	go func() {
		for sc2.Scan() {
			lines <- sc2.Text()
		}
		close(lines)
	}()
	for {
		select {
		case l := <-lines:
			if e, ok := strings.CutPrefix(l, "event: "); ok {
				events = append(events, e)
				if e == "hello" && !dispatched {
					dispatched = true
					sc.Dispatch("build")
				}
			}
			if strings.HasPrefix(l, "data: ") && strings.Contains(l, `"status":"ok"`) && strings.Contains(l, `"id":"build-1"`) {
				if events[0] != "hello" {
					t.Fatalf("%v", events)
				}
				return
			}
		case <-deadline:
			t.Fatalf("no arrival event; saw %v", events)
		}
	}
}
