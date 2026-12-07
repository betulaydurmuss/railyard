package history

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func trip(line string, n int, status string, took time.Duration) *Trip {
	due := t0.Add(time.Duration(n) * time.Hour)
	return &Trip{
		ID: fmt.Sprintf("%s-%d", line, n), Line: line, Number: n, Trigger: "schedule", Status: status,
		Due: due, Started: due.Add(2 * time.Second), Finished: due.Add(2*time.Second + took),
		Stops: []*Stop{{Station: "a", Status: status, Started: due, Finished: due.Add(took),
			Attempts: []*Attempt{{N: 1, Started: due, Finished: due.Add(took)}}}},
	}
}

func TestStoreMemory(t *testing.T) {
	s, err := Open("", 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if err := s.Add(trip("build", s.NextNumber("build"), OK, time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	s.Add(trip("deploy", s.NextNumber("deploy"), Failed, time.Second))
	got := s.Line("build", 0)
	if len(got) != 3 || got[0].Number != 5 || got[2].Number != 3 {
		t.Fatalf("kept %d, newest %d", len(got), got[0].Number)
	}
	if s.Get("build-1") != nil || s.Get("build-5") == nil {
		t.Fatal("old trips should be forgotten, new ones found")
	}
	if r := s.Recent(2); len(r) != 2 || r[0].ID != "build-5" || r[1].ID != "build-4" {
		t.Fatalf("recent %v", r[0].ID)
	}
	if n := len(s.Since(t0.Add(4 * time.Hour))); n != 2 {
		t.Fatalf("since %d", n)
	}
	// Snapshots are copies.
	got[0].Stops[0].Status = "changed"
	if s.Get("build-5").Stops[0].Status != OK {
		t.Fatal("a snapshot shared memory with the store")
	}
}

func TestStoreFile(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		s.Add(trip("build", s.NextNumber("build"), OK, time.Minute))
	}
	s.Close()
	// A torn last line is ignored.
	f, _ := os.OpenFile(filepath.Join(dir, "trips.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"id":"build-9","li`)
	f.Close()

	s, err = Open(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got := s.Line("build", 0)
	if len(got) != 2 || got[0].Number != 4 {
		t.Fatalf("reloaded %d trips", len(got))
	}
	if n := s.NextNumber("build"); n != 5 {
		t.Fatalf("numbering restarted at %d", n)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "trips.jsonl"))
	if lines := len(splitLines(b)); lines != 2 {
		t.Fatalf("file not compacted: %d lines", lines)
	}
}

func splitLines(b []byte) []string {
	var out []string
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, string(b[start:i]))
			start = i + 1
		}
	}
	return out
}

func TestTripHelpers(t *testing.T) {
	tr := trip("x", 1, OK, time.Minute)
	if tr.Delay() != 2*time.Second || tr.Duration(time.Time{}) != time.Minute {
		t.Fatalf("delay %s duration %s", tr.Delay(), tr.Duration(time.Time{}))
	}
	tr.Finished = time.Time{}
	if d := tr.Duration(tr.Started.Add(time.Second)); d != time.Second {
		t.Fatalf("running duration %s", d)
	}
	if tr.Retried() || tr.Stop("a") == nil || tr.Stop("b") != nil {
		t.Fatal("helpers")
	}
	if !Done(OK) || Done(Running) {
		t.Fatal("Done")
	}
}

func TestStats(t *testing.T) {
	newest := []*Trip{
		trip("l", 6, OK, 10*time.Second),
		trip("l", 5, OK, 20*time.Second),
		trip("l", 4, Skipped, 0),
		trip("l", 3, OK, 30*time.Second),
		trip("l", 2, Failed, 40*time.Second),
		trip("l", 1, OK, 50*time.Second),
	}
	newest[3].Stops[0].Attempts = append(newest[3].Stops[0].Attempts, &Attempt{N: 2})
	st := Stats(newest)
	if st.Trips != 6 || st.OK != 4 || st.Failed != 1 || st.Skipped != 1 || st.Retried != 1 {
		t.Fatalf("%+v", st)
	}
	if st.Rate != 0.8 || st.P50 != 30*time.Second || st.AvgDelay != 2*time.Second {
		t.Fatalf("rate %v p50 %s delay %s", st.Rate, st.P50, st.AvgDelay)
	}
	if st.Streak != 3 || st.StreakOf != OK {
		t.Fatalf("streak %d %s", st.Streak, st.StreakOf)
	}
	if st.Level != MinorDelays {
		t.Fatalf("level %s", st.Level)
	}
	if len(st.Stations) != 1 || st.Stations[0].Failures != 1 || st.Stations[0].Retries != 1 {
		t.Fatalf("stations %+v", st.Stations)
	}
}

func TestLevels(t *testing.T) {
	mk := func(ss ...string) []*Trip {
		var out []*Trip
		for i, s := range ss {
			out = append(out, trip("l", len(ss)-i, s, time.Second))
		}
		return out
	}
	cases := []struct {
		trips []*Trip
		want  string
	}{
		{nil, NoService},
		{mk(OK, OK, OK), GoodService},
		{mk(OK, Failed, OK), MinorDelays},
		{mk(Failed, Failed, OK), SevereDelays},
		{mk(OK, Failed, Failed, Failed, OK), SevereDelays},
	}
	for i, c := range cases {
		if got := Stats(c.trips).Level; got != c.want {
			t.Errorf("%d: %s, want %s", i, got, c.want)
		}
	}
}
