package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/betulaydurmuss/railyard/internal/config"
	"github.com/betulaydurmuss/railyard/internal/cron"
)

func init() {
	register(command{"check", "validate a configuration and print its lines", check})
	register(command{"next", "list the upcoming departures", next})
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
