package runner

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the command under test.
func TestMain(m *testing.M) {
	switch os.Getenv("RUNNER_HELPER") {
	case "echo":
		os.Stdout.WriteString("out:" + os.Getenv("GREETING") + ":" + os.Getenv("RAILYARD_STATION") + "\n")
		os.Stderr.WriteString("err\n")
		os.Exit(0)
	case "fail":
		os.Exit(3)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(t *testing.T, mode string, env map[string]string) Job {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNNER_HELPER", mode)
	return Job{Trip: "t1", Line: "l", Station: "s", Run: []string{exe}, Env: env, Timeout: 30 * time.Second}
}

func TestRunOutput(t *testing.T) {
	var out Tail
	res := Exec{}.Run(context.Background(), helper(t, "echo", map[string]string{"GREETING": "hi"}), &out)
	if !res.OK() {
		t.Fatalf("%+v", res)
	}
	got := out.String()
	if !strings.Contains(got, "out:hi:s") || !strings.Contains(got, "err") {
		t.Fatalf("output %q", got)
	}
}

func TestRunExit(t *testing.T) {
	var out Tail
	res := Exec{}.Run(context.Background(), helper(t, "fail", nil), &out)
	if res.OK() || res.Exit != 3 || res.Err != nil {
		t.Fatalf("%+v", res)
	}
}

func TestRunTimeout(t *testing.T) {
	j := helper(t, "sleep", nil)
	j.Timeout = 200 * time.Millisecond
	start := time.Now()
	res := Exec{Grace: time.Second}.Run(context.Background(), j, &Tail{})
	if !res.TimedOut || res.OK() {
		t.Fatalf("%+v", res)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
}

func TestRunCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	res := Exec{Grace: time.Second}.Run(ctx, helper(t, "sleep", nil), &Tail{})
	if res.Err == nil || res.Err.Error() != "cancelled" {
		t.Fatalf("%+v", res)
	}
}

func TestRunMissing(t *testing.T) {
	res := Exec{}.Run(context.Background(), Job{Run: []string{"railyard-no-such-command"}}, &Tail{})
	if res.Err == nil || res.OK() {
		t.Fatalf("%+v", res)
	}
	if res = (Exec{}).Run(context.Background(), Job{}, &Tail{}); res.Err == nil {
		t.Fatal("empty job should fail")
	}
}

func TestShell(t *testing.T) {
	var out Tail
	script := "echo one && echo two"
	res := Exec{}.Run(context.Background(), Job{Run: []string{script}, Shell: true, Timeout: 30 * time.Second}, &out)
	if !res.OK() {
		t.Fatalf("%+v %s", res, out.String())
	}
	got := strings.ReplaceAll(out.String(), "\r", "")
	if runtime.GOOS == "windows" {
		got = strings.ReplaceAll(got, " \n", "\n")
	}
	if got != "one\ntwo\n" {
		t.Fatalf("%q", got)
	}
}

func TestTail(t *testing.T) {
	tl := &Tail{Max: 8}
	tl.Write([]byte("abcd"))
	tl.Write([]byte("efgh"))
	if tl.String() != "abcdefgh" {
		t.Fatalf("%q", tl.String())
	}
	tl.Write([]byte("ij"))
	if got := tl.String(); got != "[2 earlier bytes not kept]\ncdefghij" {
		t.Fatalf("%q", got)
	}
	tl.Write([]byte("0123456789"))
	if got := tl.String(); got != "[12 earlier bytes not kept]\n23456789" || tl.Len() != 8 {
		t.Fatalf("%q", got)
	}
}
