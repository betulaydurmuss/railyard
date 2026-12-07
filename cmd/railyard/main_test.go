package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/betulaydurmuss/railyard/internal/config"
)

func TestUsageAndVersion(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(nil, &out, &errb); code != 2 || !strings.Contains(errb.String(), "serve") {
		t.Fatalf("usage %d %q", code, errb.String())
	}
	if code := run([]string{"nope"}, &out, &errb); code != 2 {
		t.Fatal("unknown command")
	}
	if code := run([]string{"version"}, &out, &errb); code != 0 || !strings.HasPrefix(out.String(), "railyard ") {
		t.Fatalf("version %q", out.String())
	}
}

// sample only runs the go tool, which every test machine has.
const sample = `{"lines": [
  {"id": "build", "schedule": "@hourly", "stations": [
    {"id": "one", "run": ["go", "env", "GOOS"]},
    {"id": "two", "run": ["go", "env", "GOARCH"], "after": ["one"]},
    {"id": "three", "run": ["go", "version"], "after": ["one"]}
  ]},
  {"id": "after", "follows": ["build"], "stations": [{"id": "x", "run": ["go", "env", "GOROOT"]}]},
  {"id": "broken", "stations": [{"id": "bad", "run": ["go", "tool", "railyard-missing-tool"], "retries": 0}]}
]}`

func writeConfig(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "railyard.json")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckAndNext(t *testing.T) {
	path := writeConfig(t, sample)
	var out, errb bytes.Buffer
	if code := run([]string{"check", path}, &out, &errb); code != 0 {
		t.Fatalf("check %d %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "one -> {two, three}") || !strings.Contains(out.String(), "after build") {
		t.Fatalf("check output:\n%s", out.String())
	}
	out.Reset()
	if code := run([]string{"next", "-n", "3", path}, &out, &errb); code != 0 {
		t.Fatalf("next %d %s", code, errb.String())
	}
	if lines := strings.Count(out.String(), "\n"); lines != 4 || !strings.Contains(out.String(), "after") {
		t.Fatalf("next output:\n%s", out.String())
	}
	bad := writeConfig(t, `{"lines": [{"id": "x", "stations": []}]}`)
	errb.Reset()
	if code := run([]string{"check", bad}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no stations") {
		t.Fatalf("bad config %d %s", code, errb.String())
	}
}

func TestRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	path := writeConfig(t, sample)
	var out, errb bytes.Buffer
	if code := run([]string{"run", "-follow", "-v", path, "build"}, &out, &errb); code != 0 {
		t.Fatalf("run %d %s\n%s", code, errb.String(), out.String())
	}
	got := out.String()
	for _, want := range []string{"build        arrived ok", "after        arrived ok", "| go version"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"run", path, "broken"}, &out, &errb); code != 1 || !strings.Contains(out.String(), "[failed]") {
		t.Fatalf("broken %d\n%s", code, out.String())
	}
	if code := run([]string{"run", path, "missing"}, &out, &errb); code != 1 {
		t.Fatal("unknown line should fail")
	}
}

func TestOnly(t *testing.T) {
	n, err := config.Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	sub, err := only(n, "build", false)
	if err != nil || len(sub.Lines) != 1 || sub.Lines[0].Sched() != nil {
		t.Fatalf("%v %+v", err, sub)
	}
	sub, err = only(n, "build", true)
	if err != nil || len(sub.Lines) != 2 || sub.Lines[1].Follows[0] != "build" {
		t.Fatalf("%v %+v", err, sub)
	}
	if n.Line("build").Sched() == nil {
		t.Fatal("the original network lost its schedule")
	}
}

func TestPanelAddress(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:1", "[::1]:1", "localhost:1"} {
		if err := checkPanel(ok, false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if err := checkPanel("0.0.0.0:1", false); err == nil {
		t.Error("0.0.0.0 allowed without -listen-any")
	}
	if err := checkPanel("0.0.0.0:1", true); err != nil {
		t.Error(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"serve", "-demo", "-listen-any", "-addr", "0.0.0.0:0", "-token", ""}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "needs -token") {
		t.Fatalf("%d %s", code, errb.String())
	}
	if u := panelURL("127.0.0.1:8746", "a b"); u != "http://127.0.0.1:8746/?token=a+b" {
		t.Fatal(u)
	}
	if got := until(90 * 60e9); got != "1h30m" {
		t.Fatal(got)
	}
}
