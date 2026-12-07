package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/cron"
	"github.com/betulaydurmuss/railyard/internal/history"
	"github.com/betulaydurmuss/railyard/internal/runner"
	"github.com/betulaydurmuss/railyard/internal/sched"
)

func init() {
	register(command{"check", "validate a configuration and print its lines", check})
	register(command{"next", "list the upcoming departures", next})
	register(command{"run", "run one line now, in the foreground", runLine})
}

func configArg(fs interface {
	NArg() int
	Arg(int) string
}, at int) string {
	if fs.NArg() > at {
		return fs.Arg(at)
	}
	return "railyard.json"
}

func check(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("check", stderr, "[config]")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := configArg(fs, 0)
	n, err := config.Load(path)
	if err != nil {
		return err
	}
	stations := 0
	for _, l := range n.Lines {
		stations += len(l.Stations)
	}
	fmt.Fprintf(stdout, "ok: %s: %d lines, %d stations, timezone %s, %d stations at a time\n\n", path, len(n.Lines), stations, n.Location(), n.MaxParallel)
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "LINE\tDEPARTS\tROUTE")
	for _, l := range n.Lines {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", l.ID, departs(l), Route(l))
	}
	return tw.Flush()
}

func departs(l *config.Line) string {
	var parts []string
	if l.Schedule != "" {
		parts = append(parts, l.Schedule)
	}
	if len(l.Follows) > 0 {
		parts = append(parts, "after "+strings.Join(l.Follows, ", "))
	}
	if len(parts) == 0 {
		parts = append(parts, "by hand")
	}
	s := strings.Join(parts, "; ")
	if l.Paused {
		s += " (paused)"
	}
	return s
}

// Route writes a line's stations in stages: stations at the same depth
// run side by side and are grouped in braces.
func Route(l *config.Line) string {
	tracks := l.Tracks()
	var stages [][]string
	for _, s := range l.Order() {
		d := tracks[s.ID][0]
		for len(stages) <= d {
			stages = append(stages, nil)
		}
		stages[d] = append(stages[d], s.ID)
	}
	out := make([]string, len(stages))
	for i, st := range stages {
		if len(st) == 1 {
			out[i] = st[0]
		} else {
			out[i] = "{" + strings.Join(st, ", ") + "}"
		}
	}
	return strings.Join(out, " -> ")
}

func next(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("next", stderr, "[config]")
	count := fs.Int("n", 10, "how many departures")
	if err := fs.Parse(args); err != nil {
		return err
	}
	n, err := config.Load(configArg(fs, 0))
	if err != nil {
		return err
	}
	type dep struct {
		at   time.Time
		line *config.Line
	}
	now := time.Now()
	var deps []dep
	for _, l := range n.Lines {
		if l.Sched() == nil || l.Paused {
			continue
		}
		for _, t := range cron.Upcoming(l.Sched(), now, *count) {
			deps = append(deps, dep{t, l})
		}
	}
	slices.SortStableFunc(deps, func(a, b dep) int { return a.at.Compare(b.at) })
	if len(deps) > *count {
		deps = deps[:*count]
	}
	if len(deps) == 0 {
		fmt.Fprintln(stdout, "no scheduled departures")
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "DEPARTS\tIN\tLINE\tTHEN")
	for _, d := range deps {
		then := ""
		if f := n.Followers(d.line.ID); len(f) > 0 {
			var ids []string
			for _, l := range f {
				ids = append(ids, l.ID)
			}
			then = strings.Join(ids, ", ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", d.at.In(n.Location()).Format("Mon 02 Jan 15:04:05"), until(d.at.Sub(now)), d.line.ID, then)
	}
	return tw.Flush()
}

func until(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func runLine(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("run", stderr, "[config] line")
	follow := fs.Bool("follow", false, "also run the lines that follow it")
	verbose := fs.Bool("v", false, "print each station's output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var path, id string
	switch fs.NArg() {
	case 1:
		path, id = "railyard.json", fs.Arg(0)
	case 2:
		path, id = fs.Arg(0), fs.Arg(1)
	default:
		fs.Usage()
		return errUsage
	}
	full, err := config.Load(path)
	if err != nil {
		return err
	}
	if full.Line(id) == nil {
		return fmt.Errorf("no line %q in %s", id, path)
	}
	n, err := only(full, id, *follow)
	if err != nil {
		return err
	}
	h, err := history.Open("", 0)
	if err != nil {
		return err
	}
	sc := sched.New(sched.Options{Network: n, Runner: runner.Exec{}, History: h})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	events, unsub := sc.Subscribe()
	defer unsub()
	done := make(chan struct{})
	go func() { sc.Run(ctx); close(done) }()
	for {
		if _, err := sc.Dispatch(id); !errors.Is(err, sched.ErrNotRunning) {
			if err != nil {
				return err
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return watch(ctx, sc, events, len(n.Lines), *verbose, stdout, done)
}

// only keeps one line, and with follow every line downstream of it, all
// stripped of schedules so nothing else departs.
func only(full *config.Network, id string, follow bool) (*config.Network, error) {
	keep := map[string]bool{id: true}
	if follow {
		queue := []string{id}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, f := range full.Followers(cur) {
				if !keep[f.ID] {
					keep[f.ID] = true
					queue = append(queue, f.ID)
				}
			}
		}
	}
	n := &config.Network{Name: full.Name, Timezone: full.Timezone, MaxParallel: full.MaxParallel, Defaults: full.Defaults}
	for _, l := range full.Lines {
		if !keep[l.ID] {
			continue
		}
		c := *l
		c.Schedule, c.Paused = "", false
		c.Follows = slices.DeleteFunc(slices.Clone(l.Follows), func(f string) bool { return !keep[f] })
		n.Lines = append(n.Lines, &c)
	}
	return n, n.Validate()
}

func watch(ctx context.Context, sc *sched.Scheduler, events <-chan sched.Event, lines int, verbose bool, w io.Writer, done <-chan struct{}) error {
	seen := map[string]string{}
	arrived, failed := 0, 0
	for arrived < lines {
		var ev sched.Event
		select {
		case ev = <-events:
		case <-done:
			return errors.New("interrupted")
		}
		if ev.Kind != "trip" {
			continue
		}
		t := ev.Trip
		for _, st := range t.Stops {
			key := t.ID + "/" + st.Station
			if seen[key] == st.Status {
				continue
			}
			seen[key] = st.Status
			if st.Status == history.Waiting {
				continue
			}
			took := ""
			if !st.Finished.IsZero() {
				took = st.Finished.Sub(st.Started).Round(time.Millisecond).String()
			}
			extra := ""
			if n := len(st.Attempts); n > 1 && st.Status != history.Retrying {
				extra = fmt.Sprintf(" after %d attempts", n)
			}
			fmt.Fprintf(w, "%-10s %-9s %-20s %s%s\n", t.Line, "["+st.Status+"]", st.Station, took, extra)
			if verbose && history.Done(st.Status) && st.Status != history.Skipped {
				if out, ok := sc.Output(t.ID, st.Station); ok && out != "" {
					for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
						fmt.Fprintf(w, "    | %s\n", l)
					}
				}
			}
		}
		if history.Done(t.Status) {
			arrived++
			fmt.Fprintf(w, "%-10s arrived %s in %s\n", t.Line, t.Status, t.Duration(t.Finished).Round(time.Millisecond))
			if t.Status != history.OK {
				failed++
				// Lines after a failed one will not depart.
				break
			}
		}
	}
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	if failed > 0 {
		return errors.New("a line did not arrive cleanly")
	}
	return nil
}
