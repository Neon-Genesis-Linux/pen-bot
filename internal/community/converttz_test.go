package community

import (
	"errors"
	"testing"
	"time"
)

func TestParseConvertTimeTimeOnlyUsesToday(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	utc, err := time.LoadLocation("UTC")
	if err != nil {
		t.Fatalf("load UTC: %v", err)
	}

	// July is daylight saving time in Berlin. A time-only value must keep
	// the offset in force on this date, not the winter offset of January 1.
	now := time.Date(2026, time.July, 15, 12, 0, 0, 0, loc)

	got, layout, err := parseConvertTime("15:04", loc, now)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if layout != "15:04" {
		t.Errorf("layout = %q, want %q", layout, "15:04")
	}
	if got.Hour() != 15 || got.Minute() != 4 {
		t.Errorf("time of day = %v, want 15:04", got)
	}
	if got.Year() != now.Year() || got.Month() != now.Month() || got.Day() != now.Day() {
		t.Errorf("date = %v, want %v", got, now)
	}
	if got.Location() != loc {
		t.Errorf("location = %v, want %v", got.Location(), loc)
	}

	wantUTC := "13:04"
	if gotUTC := got.In(utc).Format("15:04"); gotUTC != wantUTC {
		t.Errorf("UTC time = %v, want %v (winter offset would give 14:04)", gotUTC, wantUTC)
	}
}

func TestParseConvertTimeWithDateIsUnchanged(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatalf("load location: %v", err)
	}
	now := time.Date(2026, time.July, 15, 12, 0, 0, 0, loc)

	got, layout, err := parseConvertTime("2024-01-02 15:04:05", loc, now)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if layout != "2006-01-02 15:04:05" {
		t.Errorf("layout = %q, want %q", layout, "2006-01-02 15:04:05")
	}
	if got.Year() != 2024 || got.Month() != time.January || got.Day() != 2 ||
		got.Hour() != 15 || got.Minute() != 4 || got.Second() != 5 {
		t.Errorf("parsed time = %v, want 2024-01-02 15:04:05", got)
	}
}

func TestLoadTimezone(t *testing.T) {
	for _, name := range []string{"", "   ", "Invalid/Zone"} {
		if _, err := loadTimezone(name); err == nil {
			t.Errorf("loadTimezone(%q) = nil error, want an error", name)
		}
	}
	if got, err := loadTimezone(" UTC "); err != nil || got != time.UTC {
		t.Errorf("loadTimezone(UTC) = %v, %v", got, err)
	}
}

func TestFormatConvertedKeepsDateAcrossMidnight(t *testing.T) {
	now := time.Date(2026, time.December, 31, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		value  string
		offset int
		want   string
	}{
		{"23:30", 9, "2027-01-01 08:30"},
		{"00:30:45", -1, "2026-12-30 23:30:45"},
		{"12:00", 9, "21:00"},
		{"0000-01-02", 0, "0000-01-02"},
		{"2026-02-28T23:00:00Z", 2, "2026-03-01T01:00:00+02:00"},
	} {
		parsed, layout, err := parseConvertTime(tc.value, time.UTC, now)
		if err != nil {
			t.Fatal(err)
		}
		if got := formatConverted(parsed, layout, time.FixedZone("to", tc.offset*3600)); got != tc.want {
			t.Errorf("%s converted to %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestParseConvertTimeRejectsUnknownFormat(t *testing.T) {
	loc, err := time.LoadLocation("UTC")
	if err != nil {
		t.Fatalf("load UTC: %v", err)
	}

	_, _, err = parseConvertTime("not a time", loc, time.Now().In(loc))
	if !errors.Is(err, errUnrecognizedTime) {
		t.Errorf("error = %v, want %v", err, errUnrecognizedTime)
	}
}
