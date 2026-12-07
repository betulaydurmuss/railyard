package demo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/runner"
)

func TestNetwork(t *testing.T) {
	n := Load()
	if len(n.Lines) != 8 || len(n.Followers("ingest")) != 2 {
		t.Fatalf("%d lines", len(n.Lines))
	}
	for _, l := range n.Lines {
		for _, s := range l.Stations {
			if _, ok := profiles[s.ID]; !ok {
				t.Errorf("station %s has no profile", s.ID)
			}
		}
	}
}

func TestRunner(t *testing.T) {
	r := NewRunner(1, 50)
	var out runner.Tail
	res := r.Run(context.Background(), runner.Job{Station: "unit", Run: []string{"demo"}, Attempt: 1}, &out)
	if !strings.Contains(out.String(), "attempt 1") {
		t.Fatalf("%q", out.String())
	}
	if !res.OK() && !strings.Contains(out.String(), "error:") {
		t.Fatalf("failure without a reason: %q", out.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res := NewRunner(2, 1).Run(ctx, runner.Job{Station: "reindex"}, &out); res.OK() {
		t.Fatal("cancelled run succeeded")
	}
}

func TestSeed(t *testing.T) {
	n := Load()
	h, _ := history.Open("", 0)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	Seed(h, n, now, 48*time.Hour, 7)
	ingest := h.Line("ingest", 0)
	if len(ingest) < 100 {
		t.Fatalf("%d ingest trips", len(ingest))
	}
	if len(h.Line("reports", 0)) == 0 || len(h.Line("deploy", 0)) == 0 {
		t.Fatal("following lines were not seeded")
	}
	if len(h.Line("cleanup", 0)) != 0 {
		t.Fatal("a suspended line was seeded")
	}
	var failed, retried int
	for _, tr := range h.Recent(0) {
		if tr.Finished.After(now) || tr.Started.Before(tr.Due) {
			t.Fatalf("trip %s outside its window", tr.ID)
		}
		if tr.Status == history.Failed {
			failed++
		}
		if tr.Retried() {
			retried++
		}
		for _, s := range tr.Stops {
			if s.Status == "" {
				t.Fatalf("%s/%s has no status", tr.ID, s.Station)
			}
		}
	}
	if failed == 0 || retried == 0 {
		t.Fatalf("seed is too clean: %d failed, %d retried", failed, retried)
	}
	if h.NextNumber("ingest") != ingest[0].Number+1 {
		t.Fatal("numbering")
	}
}
