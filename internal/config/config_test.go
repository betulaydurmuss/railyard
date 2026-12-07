package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const good = `{
  "name": "yard",
  "timezone": "UTC",
  "defaults": {"timeout": "2m", "retries": 1, "env": {"STAGE": "ci"}},
  "lines": [
    {"id": "build", "name": "Build", "schedule": "0 2 * * *", "stations": [
      {"id": "test", "run": ["go", "test", "./..."], "after": ["fetch"]},
      {"id": "fetch", "run": ["git", "pull"], "timeout": "30s", "retries": 0},
      {"id": "vet", "run": ["go", "vet", "./..."], "after": ["fetch"]},
      {"id": "pack", "run": ["make dist"], "shell": true, "after": ["test", "vet"], "env": {"STAGE": "dist"}}
    ]},
    {"id": "deploy", "color": "#123456", "follows": ["build"], "overlap": "queue", "stations": [
      {"id": "ship", "run": ["./ship.sh"]}
    ]}
  ]
}`

func TestParse(t *testing.T) {
	n, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	b := n.Line("build")
	if b.Color != Palette[0] || b.Overlap != "skip" || b.Sched() == nil {
		t.Fatalf("defaults not applied: %+v", b)
	}
	var order []string
	for _, s := range b.Order() {
		order = append(order, s.ID)
	}
	if got := strings.Join(order, ","); got != "fetch,test,vet,pack" {
		t.Fatalf("order %s", got)
	}
	fetch, test, pack := b.Station("fetch"), b.Station("test"), b.Station("pack")
	if time.Duration(fetch.Timeout) != 30*time.Second || *fetch.Retries != 0 {
		t.Fatalf("explicit values lost: %+v", fetch)
	}
	if time.Duration(test.Timeout) != 2*time.Minute || *test.Retries != 1 || test.Env["STAGE"] != "ci" {
		t.Fatalf("defaults not inherited: %+v", test)
	}
	if pack.Env["STAGE"] != "dist" {
		t.Fatalf("station env should win: %v", pack.Env)
	}
	tr := b.Tracks()
	if tr["fetch"] != [2]int{0, 0} || tr["test"] != [2]int{1, 0} || tr["vet"] != [2]int{1, 1} || tr["pack"] != [2]int{2, 0} {
		t.Fatalf("tracks %v", tr)
	}
	if f := n.Followers("build"); len(f) != 1 || f[0].ID != "deploy" {
		t.Fatalf("followers %v", f)
	}
	if n.MaxParallel != DefaultParallel {
		t.Fatalf("max parallel %d", n.MaxParallel)
	}
}

func TestErrors(t *testing.T) {
	tests := map[string]string{
		`{"lines": []}`: "no lines",
		`{"lines": [{"id": "Bad", "stations": [{"id": "a", "run": ["x"]}]}]}`:                                                                                         "lowercase",
		`{"lines": [{"id": "a", "stations": []}]}`:                                                                                                                    "no stations",
		`{"lines": [{"id": "a", "schedule": "61 * * * *", "stations": [{"id": "a", "run": ["x"]}]}]}`:                                                                 "schedule",
		`{"lines": [{"id": "a", "color": "red", "stations": [{"id": "a", "run": ["x"]}]}]}`:                                                                           "color",
		`{"lines": [{"id": "a", "overlap": "pile", "stations": [{"id": "a", "run": ["x"]}]}]}`:                                                                        "overlap",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": []}]}]}`:                                                                                              "run is empty",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x", "y"], "shell": true}]}]}`:                                                                       "single command",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"], "after": ["b"]}]}]}`:                                                                           "unknown station",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"], "after": ["a"]}]}]}`:                                                                           "itself",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"]}, {"id": "a", "run": ["y"]}]}]}`:                                                                "duplicate",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"], "retries": 11}]}]}`:                                                                            "retries",
		`{"lines": [{"id": "a", "follows": ["z"], "stations": [{"id": "a", "run": ["x"]}]}]}`:                                                                         "unknown line",
		`{"timezone": "Mars/Olympus", "lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"]}]}]}`:                                                               "timezone",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"], "timeout": 5}]}]}`:                                                                             "duration",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"]}]}], "colour": 1}`:                                                                              "unknown field",
		`{"lines": [{"id": "a", "stations": [{"id": "a", "run": ["x"], "after": ["b"]}, {"id": "b", "run": ["y"], "after": ["a"]}]}]}`:                                "loop",
		`{"lines": [{"id": "a", "follows": ["b"], "stations": [{"id": "s", "run": ["x"]}]}, {"id": "b", "follows": ["a"], "stations": [{"id": "s", "run": ["x"]}]}]}`: "loop",
	}
	for src, want := range tests {
		_, err := Parse([]byte(src))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n  err %v, want %q", src, err, want)
		}
	}
}

func TestAllErrorsReported(t *testing.T) {
	_, err := Parse([]byte(`{"lines": [{"id": "a", "color": "x", "overlap": "y", "stations": [{"id": "s", "run": []}]}]}`))
	if err == nil || strings.Count(err.Error(), "\n") < 2 {
		t.Fatalf("want three problems, got %v", err)
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "railyard.json")
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path + ".missing"); err == nil {
		t.Fatal("missing file should fail")
	}
}

func TestDurationJSON(t *testing.T) {
	b, err := Duration(90 * time.Second).MarshalJSON()
	if err != nil || string(b) != `"1m30s"` {
		t.Fatalf("%s %v", b, err)
	}
}
