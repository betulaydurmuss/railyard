// Package runner executes one station's command and captures its output.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"sync"
	"time"
)

// Job is everything needed to run a station once.
type Job struct {
	Trip    string
	Line    string
	Station string
	Attempt int
	Run     []string
	Shell   bool
	Dir     string
	Env     map[string]string
	Timeout time.Duration
}

// Result describes how a run ended.
type Result struct {
	Exit     int  `json:"exit"`
	TimedOut bool `json:"timed_out,omitempty"`
	// Err is set when the command could not run or did not exit normally.
	Err error `json:"-"`
}

// OK reports a clean exit.
func (r Result) OK() bool { return r.Err == nil && r.Exit == 0 }

// Runner runs jobs. Output from stdout and stderr goes to out.
type Runner interface {
	Run(ctx context.Context, j Job, out io.Writer) Result
}

// Exec runs real processes.
type Exec struct {
	// Grace is how long a process has to exit after being asked to stop
	// before it is killed.
	Grace time.Duration
}

// Run starts the command and waits for it, the timeout or ctx.
func (e Exec) Run(ctx context.Context, j Job, out io.Writer) Result {
	if len(j.Run) == 0 {
		return Result{Exit: -1, Err: errors.New("nothing to run")}
	}
	if j.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, j.Timeout)
		defer cancel()
	}
	name, args := j.Run[0], j.Run[1:]
	if j.Shell {
		name, args = shell(j.Run[0])
	}
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // running configured commands is the point
	cmd.Dir = j.Dir
	cmd.Env = environ(j)
	cmd.Stdout = out
	cmd.Stderr = out
	setGroup(cmd)
	cmd.Cancel = func() error { return stop(cmd) }
	grace := e.Grace
	if grace <= 0 {
		grace = 5 * time.Second
	}
	cmd.WaitDelay = grace
	err := cmd.Run()
	res := Result{Exit: exitCode(cmd, err)}
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.TimedOut = true
		res.Err = fmt.Errorf("timed out after %s", j.Timeout)
	case ctx.Err() != nil:
		res.Err = errors.New("cancelled")
	default:
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			res.Err = err
		}
	}
	return res
}

func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

func shell(script string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/C", script}
	}
	return "/bin/sh", []string{"-c", script}
}

// environ is the parent environment, the station's own variables and a
// few that tell the command where it is running.
func environ(j Job) []string {
	env := os.Environ()
	keys := make([]string, 0, len(j.Env))
	for k := range j.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+j.Env[k])
	}
	return append(env,
		"RAILYARD_TRIP="+j.Trip,
		"RAILYARD_LINE="+j.Line,
		"RAILYARD_STATION="+j.Station,
		fmt.Sprintf("RAILYARD_ATTEMPT=%d", j.Attempt),
	)
}

// Tail keeps the last Max bytes written to it. It is safe for concurrent
// use, so a run can be read while it is still writing.
type Tail struct {
	Max int

	mu      sync.Mutex
	buf     []byte
	dropped int64
}

// DefaultTail is how much output is kept per attempt.
const DefaultTail = 64 << 10

func (t *Tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	max := t.Max
	if max <= 0 {
		max = DefaultTail
	}
	n := len(p)
	if len(p) >= max {
		t.dropped += int64(len(t.buf) + len(p) - max)
		t.buf = append(t.buf[:0], p[len(p)-max:]...)
		return n, nil
	}
	if over := len(t.buf) + len(p) - max; over > 0 {
		t.dropped += int64(over)
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	t.buf = append(t.buf, p...)
	return n, nil
}

// String returns what is kept, prefixed with a note when output was cut.
func (t *Tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dropped > 0 {
		return fmt.Sprintf("[%d earlier bytes not kept]\n%s", t.dropped, t.buf)
	}
	return string(t.buf)
}

// Len is the number of bytes kept.
func (t *Tail) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.buf)
}
