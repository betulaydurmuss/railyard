package history

import (
	"sort"
	"time"
)

// Service levels, worded the way a transit status board would.
const (
	GoodService   = "good service"
	MinorDelays   = "minor delays"
	SevereDelays  = "severe delays"
	PartSuspended = "part suspended"
	Suspended     = "suspended"
	NoService     = "no service yet"
)

// LineStats summarise a line's recent trips.
type LineStats struct {
	Trips     int           `json:"trips"`
	OK        int           `json:"ok"`
	Failed    int           `json:"failed"`
	Skipped   int           `json:"skipped"`
	Cancelled int           `json:"cancelled"`
	Retried   int           `json:"retried"`
	Rate      float64       `json:"rate"`
	P50       time.Duration `json:"p50"`
	P95       time.Duration `json:"p95"`
	AvgDelay  time.Duration `json:"avg_delay"`
	Streak    int           `json:"streak"`
	// StreakOf is the status the streak counts: ok or failed.
	StreakOf string        `json:"streak_of,omitempty"`
	Level    string        `json:"level"`
	Stations []StationStat `json:"stations"`
}

// StationStat summarises one station over the same trips.
type StationStat struct {
	Station  string        `json:"station"`
	Runs     int           `json:"runs"`
	Failures int           `json:"failures"`
	Retries  int           `json:"retries"`
	Mean     time.Duration `json:"mean"`
	P95      time.Duration `json:"p95"`
}

// Window is how many recent trips the service level looks at.
const Window = 20

// Stats computes a line's figures from its trips, newest first.
func Stats(trips []*Trip) LineStats {
	var st LineStats
	var durs []time.Duration
	var delay time.Duration
	started := 0
	stations := map[string]*stationAcc{}
	var order []string
	for _, t := range trips {
		st.Trips++
		switch t.Status {
		case OK:
			st.OK++
		case Failed:
			st.Failed++
		case Skipped:
			st.Skipped++
		case Cancelled:
			st.Cancelled++
		}
		if t.Retried() {
			st.Retried++
		}
		if !t.Started.IsZero() && !t.Finished.IsZero() {
			durs = append(durs, t.Finished.Sub(t.Started))
			delay += t.Delay()
			started++
		}
		for _, s := range t.Stops {
			a := stations[s.Station]
			if a == nil {
				a = &stationAcc{}
				stations[s.Station] = a
				order = append(order, s.Station)
			}
			if s.Started.IsZero() || s.Finished.IsZero() {
				continue
			}
			a.runs++
			a.durs = append(a.durs, s.Finished.Sub(s.Started))
			if s.Status == Failed {
				a.failures++
			}
			if len(s.Attempts) > 1 {
				a.retries += len(s.Attempts) - 1
			}
		}
	}
	if ran := st.OK + st.Failed; ran > 0 {
		st.Rate = float64(st.OK) / float64(ran)
	}
	st.P50, st.P95 = quantile(durs, 0.5), quantile(durs, 0.95)
	if started > 0 {
		st.AvgDelay = delay / time.Duration(started)
	}
	for _, id := range order {
		a := stations[id]
		ss := StationStat{Station: id, Runs: a.runs, Failures: a.failures, Retries: a.retries, P95: quantile(a.durs, 0.95)}
		if a.runs > 0 {
			var sum time.Duration
			for _, d := range a.durs {
				sum += d
			}
			ss.Mean = sum / time.Duration(a.runs)
		}
		st.Stations = append(st.Stations, ss)
	}
	st.Streak, st.StreakOf = streak(trips)
	st.Level = level(trips)
	return st
}

type stationAcc struct {
	runs, failures, retries int
	durs                    []time.Duration
}

// level reads the newest Window trips. Severe: the latest finished trip
// failed after an earlier one also failed, or fewer than half got through.
// Minor: any failure or skipped departure in the window, or retries on a
// quarter of the trips. A single retry is a hiccup, not a delay.
func level(trips []*Trip) string {
	if len(trips) > Window {
		trips = trips[:Window]
	}
	var ran, ok, failed, bumpy, retried int
	lastFailed, prevFailed := false, false
	for _, t := range trips {
		switch t.Status {
		case OK, Failed:
			if ran == 0 {
				lastFailed = t.Status == Failed
			} else if ran == 1 {
				prevFailed = t.Status == Failed
			}
			ran++
			if t.Status == OK {
				ok++
			} else {
				failed++
			}
			if t.Retried() {
				retried++
			}
		case Skipped, Cancelled:
			bumpy++
		}
	}
	switch {
	case ran == 0 && bumpy == 0:
		return NoService
	case lastFailed && prevFailed, ran >= 4 && ok*2 < ran:
		return SevereDelays
	case failed > 0 || bumpy > 0 || retried*4 >= max(ran, 4):
		return MinorDelays
	default:
		return GoodService
	}
}

func quantile(ds []time.Duration, q float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(q*float64(len(s)-1) + 0.5)
	return s[i]
}

// streak counts how many of the newest finished trips share a status,
// passing over skipped and cancelled ones.
func streak(trips []*Trip) (int, string) {
	n, of := 0, ""
	for _, t := range trips {
		if t.Status != OK && t.Status != Failed {
			continue
		}
		if of == "" {
			of = t.Status
		}
		if t.Status != of {
			break
		}
		n++
	}
	return n, of
}
