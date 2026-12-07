package cron

import (
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNext(t *testing.T) {
	tests := []struct {
		expr, from, want string
	}{
		{"* * * * *", "2026-03-01 10:00", "2026-03-01 10:01"},
		{"*/15 * * * *", "2026-03-01 10:07", "2026-03-01 10:15"},
		{"0 2 * * *", "2026-03-01 02:00", "2026-03-02 02:00"},
		{"30 9 * * mon-fri", "2026-03-06 10:00", "2026-03-09 09:30"},
		{"0 0 1 * *", "2026-01-31 12:00", "2026-02-01 00:00"},
		{"0 0 29 2 *", "2026-03-01 00:00", "2028-02-29 00:00"},
		{"0 12 13 * fri", "2026-03-01 00:00", "2026-03-06 12:00"},
		{"0 0 * * 7", "2026-03-02 00:00", "2026-03-08 00:00"},
		{"5-10/2 3 * * *", "2026-03-01 03:06", "2026-03-01 03:07"},
		{"0 9 * jan,jul *", "2026-02-01 00:00", "2026-07-01 09:00"},
		{"@hourly", "2026-03-01 10:59", "2026-03-01 11:00"},
		{"@weekly", "2026-03-01 00:00", "2026-03-08 00:00"},
		{"@yearly", "2026-03-01 00:00", "2027-01-01 00:00"},
		{"0 0 31 * *", "2026-04-01 00:00", "2026-05-31 00:00"},
	}
	for _, tt := range tests {
		s, err := Parse(tt.expr, nil)
		if err != nil {
			t.Fatalf("%s: %v", tt.expr, err)
		}
		if got := s.Next(at(tt.from)); !got.Equal(at(tt.want)) {
			t.Errorf("%s after %s = %s, want %s", tt.expr, tt.from, got.Format("2006-01-02 15:04"), tt.want)
		}
	}
}

func TestNextSeconds(t *testing.T) {
	s := MustParse("* * * * *")
	from := at("2026-03-01 10:00").Add(30 * time.Second)
	if got := s.Next(from); !got.Equal(at("2026-03-01 10:01")) {
		t.Fatalf("got %s", got)
	}
}

func TestEvery(t *testing.T) {
	s, err := Parse("@every 10m", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Next(at("2026-03-01 10:07")); !got.Equal(at("2026-03-01 10:10")) {
		t.Fatalf("got %s", got)
	}
	if got := s.Next(at("2026-03-01 10:10")); !got.Equal(at("2026-03-01 10:20")) {
		t.Fatalf("on a boundary got %s", got)
	}
	if s.String() != "@every 10m0s" {
		t.Fatalf("string %q", s.String())
	}
}

func TestErrors(t *testing.T) {
	bad := map[string]string{
		"":              "empty",
		"* * * *":       "5 fields",
		"60 * * * *":    "outside",
		"* * * * mon-x": "not a number",
		"*/0 * * * *":   "bad step",
		"5-1 * * * *":   "backwards",
		"0 0 30 2 *":    "never runs",
		"@often":        "unknown macro",
		"@every 1ms":    "shorter",
		"@every soon":   "@every",
		"1,,2 * * * *":  "empty list",
	}
	for expr, want := range bad {
		_, err := Parse(expr, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", expr, err, want)
		}
	}
}

func TestLocation(t *testing.T) {
	ist := time.FixedZone("TRT", 3*3600)
	s, err := Parse("0 9 * * *", ist)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Next(at("2026-03-01 00:00")) // UTC
	if !got.Equal(at("2026-03-01 06:00")) {
		t.Fatalf("got %s", got)
	}
	if got.Location() != time.UTC {
		t.Fatalf("result should keep the caller's zone")
	}
}

func TestDaylightSaving(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	s, _ := Parse("30 2 * * *", ny)
	// 2026-03-08 02:30 does not exist in New York; the next run is the day after.
	got := s.Next(time.Date(2026, 3, 7, 12, 0, 0, 0, ny))
	if got.Day() != 9 || got.Hour() != 2 || got.Minute() != 30 {
		t.Fatalf("spring forward: got %s", got)
	}
	s, _ = Parse("30 1 * * *", ny)
	first := s.Next(time.Date(2026, 11, 1, 0, 0, 0, 0, ny))
	second := s.Next(first)
	if second.Sub(first) < 23*time.Hour {
		t.Fatalf("fall back ran twice: %s then %s", first, second)
	}
}

func TestUpcoming(t *testing.T) {
	got := Upcoming(MustParse("0 */6 * * *"), at("2026-03-01 00:00"), 4)
	want := []string{"2026-03-01 06:00", "2026-03-01 12:00", "2026-03-01 18:00", "2026-03-02 00:00"}
	if len(got) != len(want) {
		t.Fatalf("got %d", len(got))
	}
	for i := range want {
		if !got[i].Equal(at(want[i])) {
			t.Errorf("%d: %s", i, got[i])
		}
	}
}
