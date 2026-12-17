package tasks

import (
	"errors"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/MarioJames/nuevos/server"
)

func TestNextDaylightSaving(t *testing.T) {
	sched, loc, err := parseSchedule("30 2 * * *", "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-03-08: clocks jump from 02:00 to 03:00 in New York.
	after := time.Date(2026, 3, 7, 12, 0, 0, 0, loc)
	first := nextAfter(sched, loc, after)
	second := nextAfter(sched, loc, first)
	if first.IsZero() || second.IsZero() {
		t.Fatalf("next time stopped across the clock change: %s -> %s", first, second)
	}
	// 02:30 does not exist on 2026-03-08, so the next start is the day after.
	if want := time.Date(2026, 3, 9, 2, 30, 0, 0, loc); !first.Equal(want) {
		t.Fatalf("first next time = %s, want %s", first, want)
	}
	if want := time.Date(2026, 3, 10, 2, 30, 0, 0, loc); !second.Equal(want) {
		t.Fatalf("second next time = %s, want %s", second, want)
	}
}

func TestParseScheduleRefused(t *testing.T) {
	for _, c := range []struct {
		name, cron, zone string
	}{
		{"timezone in spec", "TZ=UTC * * * * *", "UTC"},
		{"equals", "= * * * *", "UTC"},
		{"descriptor", "@daily", "UTC"},
		{"four fields", "* * * *", "UTC"},
		{"six fields", "* * * * * *", "UTC"},
		{"empty cron", "", "UTC"},
		{"bad minute", "61 * * * *", "UTC"},
		{"never fires", "0 0 31 2 *", "UTC"},
		{"empty timezone", "* * * * *", ""},
		{"local timezone", "* * * * *", "Local"},
		{"unknown timezone", "* * * * *", "Nowhere/Special"},
	} {
		if _, _, err := parseSchedule(c.cron, c.zone); err == nil {
			t.Errorf("%s: accepted %q in %q", c.name, c.cron, c.zone)
		} else if e, ok := errors.AsType[*server.Error](err); !ok || e.Status != 400 {
			t.Errorf("%s: got %v, want a 400", c.name, err)
		}
	}
	for _, c := range []struct{ cron, zone string }{
		{"* * * * *", "UTC"},
		{"30 2 * * *", "America/New_York"},
		{"0 0 29 2 *", "Europe/Berlin"},
	} {
		if _, _, err := parseSchedule(c.cron, c.zone); err != nil {
			t.Errorf("accepted %q in %q refused: %v", c.cron, c.zone, err)
		}
	}
}
