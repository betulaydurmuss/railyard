package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/betulaydurmuss/railyard/internal/config"
)

func init() {
	register(command{"check", "validate a configuration and print its lines", check})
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
