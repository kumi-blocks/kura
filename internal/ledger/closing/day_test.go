package closing

import (
	"testing"
	"time"
)

func loadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestComputeDayBounds(t *testing.T) {
	for _, tc := range []struct {
		name, zone, day string
		starts, ends    string
		hours           float64
	}{
		{"utc", "UTC", "2027-01-15", "2027-01-15T00:00:00Z", "2027-01-16T00:00:00Z", 24},
		{"sao paulo, three hours behind", "America/Sao_Paulo", "2027-01-15", "2027-01-15T03:00:00Z", "2027-01-16T03:00:00Z", 24},
		{"new york, spring forward", "America/New_York", "2027-03-14", "2027-03-14T05:00:00Z", "2027-03-15T04:00:00Z", 23},
		{"new york, fall back", "America/New_York", "2027-11-07", "2027-11-07T04:00:00Z", "2027-11-08T05:00:00Z", 25},
		{"sao paulo, midnight skipped by the old daylight saving", "America/Sao_Paulo", "2018-11-04", "2018-11-04T03:00:00Z", "2018-11-05T02:00:00Z", 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc := loadLocation(t, tc.zone)
			day, _ := time.Parse(dayLayout, tc.day)
			starts, ends := ComputeDayBounds(day, loc)
			if got := starts.Format(time.RFC3339); got != tc.starts {
				t.Errorf("starts at %s, want %s", got, tc.starts)
			}
			if got := ends.Format(time.RFC3339); got != tc.ends {
				t.Errorf("ends at %s, want %s", got, tc.ends)
			}
			if got := ends.Sub(starts).Hours(); got != tc.hours {
				t.Errorf("day lasts %vh, want %vh", got, tc.hours)
			}
			if next, _ := ComputeDayBounds(AddDays(day, 1), loc); !next.Equal(ends) {
				t.Errorf("next day starts at %s, not where this one ends (%s)", next, ends)
			}
			if ReadDayOf(starts, loc) != day || ReadDayOf(ends.Add(-time.Nanosecond), loc) != day {
				t.Errorf("the bounds of %s do not fall in it", tc.day)
			}
		})
	}
}

func TestReadDayOfUsesTheLedgerZone(t *testing.T) {
	instant := time.Date(2027, 1, 16, 1, 30, 0, 0, time.UTC)
	if got := FormatDay(ReadDayOf(instant, time.UTC)); got != "2027-01-16" {
		t.Errorf("utc day %s", got)
	}
	if got := FormatDay(ReadDayOf(instant, loadLocation(t, "America/Sao_Paulo"))); got != "2027-01-15" {
		t.Errorf("sao paulo day %s", got)
	}
}
